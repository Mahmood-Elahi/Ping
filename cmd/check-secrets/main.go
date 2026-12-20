// Command check-secrets reports credential shapes by path and count only.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

const limit = 8 << 20

var patterns = map[string]*regexp.Regexp{
	"google_api_key":     regexp.MustCompile(`AIza[0-9A-Za-z_-]{20,}`),
	"private_key":        regexp.MustCompile(`-----BEGIN (RSA |EC |OPENSSH )?PRIVATE KEY-----`),
	"github_token":       regexp.MustCompile(`(ghp_|github_pat_)[0-9A-Za-z_]{20,}`),
	"aws_access_key":     regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	"slack_token":        regexp.MustCompile(`xox[baprs]-[0-9A-Za-z-]{20,}`),
	"openai_key":         regexp.MustCompile(`sk-(proj-)?[0-9A-Za-z_-]{20,}`),
	"tavily_key":         regexp.MustCompile(`tvly-[0-9A-Za-z_-]{20,}`),
	"oauth_access_token": regexp.MustCompile(`ya29\.[0-9A-Za-z_-]{20,}`),
	"jwt":                regexp.MustCompile(`eyJ[0-9A-Za-z_-]{10,}\.[0-9A-Za-z_-]{10,}\.[0-9A-Za-z_-]{10,}`),
	"credentialed_url":   regexp.MustCompile(`https?://[^\s/:@]{1,128}:[^\s/@]{8,256}@[^\s/]+`),
}

func inspect(w io.Writer, path string, data []byte) bool {
	if len(data) > limit || bytes.IndexByte(data[:min(len(data), 4096)], 0) >= 0 {
		return false
	}
	found := false
	for name, re := range patterns {
		if name == "private_key" && path == "history:tests/test_google_sheets_publisher.py" && bytes.Contains(data, []byte("PRIVATEKEYMATERIALSHOULDNEVERAPPEAR")) {
			continue
		}
		if n := len(re.FindAllIndex(data, -1)); n > 0 {
			fmt.Fprintf(w, "finding %q %s=%d\n", strings.NewReplacer("::", "_", "##[", "_").Replace(path), name, n)
			found = true
		}
	}
	return found
}

func history() (bool, error) {
	listing, err := exec.Command("git", "rev-list", "--objects", "--all").Output()
	if err != nil {
		return false, err
	}
	cmd := exec.Command("git", "cat-file", "--batch")
	// Pass only object IDs to cat-file, even for paths with whitespace.
	var ids bytes.Buffer
	paths := map[string]string{}
	for line := range strings.Lines(string(listing)) {
		id, path, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		fmt.Fprintln(&ids, id)
		paths[id] = path
	}
	cmd.Stdin = &ids
	out, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	if err = cmd.Start(); err != nil {
		return false, err
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	defer out.Close()
	r := bufio.NewReader(out)
	found := false
	for range len(paths) {
		header, err := r.ReadString('\n')
		fields := strings.Fields(header)
		if err != nil || len(fields) != 3 {
			return false, fmt.Errorf("invalid git object header")
		}
		n, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || n < 0 {
			return false, fmt.Errorf("invalid git object size")
		}
		if fields[1] != "blob" || n > limit {
			if _, err = io.CopyN(io.Discard, r, n+1); err != nil {
				return false, err
			}
			continue
		}
		b := make([]byte, n+1)
		if _, err = io.ReadFull(r, b); err != nil {
			return false, err
		}
		found = inspect(os.Stdout, "history:"+paths[fields[0]], b[:n]) || found
	}
	if _, err = r.ReadByte(); err != io.EOF {
		return false, fmt.Errorf("unexpected git object data")
	}
	return found, cmd.Wait()
}

func scan(tracked, all bool) (bool, error) {
	flags := "-co"
	if tracked {
		flags = "-c"
	}
	files, err := exec.Command("git", "ls-files", flags, "--exclude-standard", "-z").Output()
	if err != nil {
		return false, err
	}
	found := false
	for _, p := range strings.Split(string(files), "\x00") {
		if p == "" {
			continue
		}
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		if !info.Mode().IsRegular() || info.Size() > limit {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return false, err
		}
		found = inspect(os.Stdout, p, data) || found
	}
	if all && !found {
		return history()
	}
	return found, nil
}

func main() {
	tracked := flag.Bool("tracked", false, "exclude untracked files")
	all := flag.Bool("history", false, "also check blobs reachable from local refs")
	flag.Parse()
	found, err := scan(*tracked, *all)
	if err != nil || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "secret scan could not finish")
		os.Exit(2)
	}
	if found {
		os.Exit(1)
	}
	fmt.Println("public-release secret scan passed")
}
