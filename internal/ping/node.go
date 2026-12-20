package ping

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Worker serializes framed operations over a single subprocess. Browser
// contexts belong to a traversal. Dispatch frames count even when a later
// frame is lost to a timeout or the subprocess crashes.
type Worker struct {
	linkedIn bool
	review   bool
	Script   string
	mu       sync.Mutex
	cmd      *exec.Cmd
	in       io.WriteCloser
	out      *bufio.Scanner
}

var nonce atomic.Uint64

func nextID() string { return strconv.FormatUint(nonce.Add(1), 36) }

type browserFrame struct {
	V        int    `json:"v"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Ordinal  int    `json:"ordinal"`
	OK       *bool  `json:"ok"`
	Actions  int    `json:"actions"`
	Requests int    `json:"requests"`
	Status   int    `json:"status"`
	Data     Object `json:"data"`
	Error    *struct {
		Code      string `json:"code"`
		Phase     string `json:"phase"`
		Retryable bool   `json:"retryable"`
	} `json:"error"`
}
type browserTransport interface {
	call(context.Context, string, Object, func()) (browserFrame, error)
}

var errProtocol = errors.New("invalid Node protocol")

func (w *Worker) start() error {
	if w.cmd != nil {
		return nil
	}
	cmd := exec.Command("node", first(w.Script, "internal/browser/worker.mjs"))
	cmd.Stderr = os.Stderr
	// Never pass database, service-account or workflow credentials to Node.
	cmd.Env = []string{}
	for _, k := range []string{"PATH", "HOME", "USER", "TMPDIR", "TEMP", "SystemRoot", "USERPROFILE", "LANG", "LC_ALL", "TZ", "DISPLAY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "PLAYWRIGHT_BROWSERS_PATH"} {
		if val, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+val)
		}
	}
	if w.linkedIn {
		cmd.Env = append(cmd.Env, "PING_LINKEDIN=1")
		for _, k := range []string{"LINKEDIN_USERNAME", "LINKEDIN_PASSWORD", "LINKEDIN_COOKIES_FILE", "LINKEDIN_LI_AT", "LINKEDIN_CHROME_PROFILE_DIR"} {
			if v, ok := os.LookupEnv(k); ok {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
		}
	}
	input, e := cmd.StdinPipe()
	if e != nil {
		return e
	}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		input.Close()
		return e
	}
	if e = cmd.Start(); e != nil {
		input.Close()
		stdout.Close()
		return e
	}
	w.in = input
	w.out = bufio.NewScanner(stdout)
	w.out.Buffer(nil, 20<<20)
	w.cmd = cmd
	return nil
}

func (w *Worker) stop(force bool) error {
	if w.cmd == nil {
		return nil
	}
	w.in.Close()
	p := w.cmd.Process
	if force {
		_ = p.Signal(os.Interrupt)
	}
	timer := time.AfterFunc(2*time.Second, func() { _ = p.Kill() })
	defer timer.Stop()
	e := w.cmd.Wait()
	w.cmd = nil
	return e
}
func (w *Worker) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stop(false)
}

func (w *Worker) call(ctx context.Context, op string, args Object, dispatch func()) (browserFrame, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var empty browserFrame
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	id := nextID()
	input := compact(Object{"v": 1, "op": op, "id": id, "args": args})
	limit := 1 << 20
	if w.review {
		limit = 16 << 20
	}
	if len(input) > limit {
		return empty, errLimit
	}
	if e := w.start(); e != nil {
		return empty, fmt.Errorf("start Node worker: %w", e)
	}
	proc := w.cmd.Process
	done := make(chan struct{})
	stopCancel := context.AfterFunc(ctx, func() {
		defer close(done)
		_ = proc.Signal(os.Interrupt)
		_ = w.in.Close()
		// A stuck browser must not leave the pipe open indefinitely.
		time.AfterFunc(2*time.Second, func() { _ = proc.Kill() })
	})
	result, err := w.exchange(id, input, dispatch)
	if !stopCancel() {
		<-done
	}
	if e := ctx.Err(); e != nil {
		err = e
	}
	if err != nil {
		_ = w.stop(true)
	}
	return result, err
}

func (w *Worker) exchange(id, input string, dispatch func()) (browserFrame, error) {
	var empty browserFrame
	if _, e := io.WriteString(w.in, input+"\n"); e != nil {
		return empty, e
	}
	requests := 0
	for w.out.Scan() {
		b := w.out.Bytes()
		var f browserFrame
		if !utf8.Valid(b) || !decode(string(b), &f) || f.V != 1 || f.ID != id {
			return empty, errProtocol
		}
		switch f.Type {
		case "dispatch":
			if w.review {
				return empty, errProtocol
			}
			if f.Ordinal != requests+1 || f.OK != nil {
				return empty, errProtocol
			}
			requests++
			if dispatch != nil {
				dispatch()
			}
		case "result":
			if w.review && (f.Actions != 0 || f.Status != 0) || f.OK == nil || f.Requests != requests || f.Actions < 0 || f.Status < 0 || f.Status > 599 {
				return empty, errProtocol
			}
			if *f.OK {
				if f.Data == nil || f.Error != nil {
					return empty, errProtocol
				}
				return f, nil
			}
			if f.Error == nil || f.Error.Code == "" || f.Error.Phase == "" || f.Data != nil {
				return empty, errProtocol
			}
			switch f.Error.Code {
			case "protected":
				if w.review {
					return f, errors.New("managed worksheet is protected")
				}
				return f, errProtocol
			case "identity":
				return f, errIdentity
			case "blocked":
				return f, errBlocked
			case "limit":
				return f, errLimit
			case "invalid_request":
				return f, errProtocol
			}
			if f.Error.Retryable && !contains(f.Error.Phase, "selector", "input", "release") {
				return f, errTransient
			}
			return f, errSchema
		default:
			return empty, errProtocol
		}
	}
	if e := w.out.Err(); e != nil {
		return empty, fmt.Errorf("%w: %s", errProtocol, strings.TrimSpace(e.Error()))
	}
	return empty, fmt.Errorf("%w: missing result", errProtocol)
}
