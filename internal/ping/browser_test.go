package ping

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type renderedReplay struct{ rt roundTrip }

func (r renderedReplay) call(ctx context.Context, op string, args Object, dispatch func()) (browserFrame, error) {
	if op == "release" {
		return browserFrame{}, nil
	}
	req, e := http.NewRequestWithContext(ctx, "GET", field(args, "url"), nil)
	if e != nil {
		return browserFrame{}, e
	}
	dispatch()
	resp, e := r.rt.RoundTrip(req)
	if e != nil {
		return browserFrame{Requests: 1, Actions: 1}, errTransient
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(resp.Body)
	return browserFrame{Data: Object{"html": string(b), "finalURL": resp.Request.URL.String()}, Requests: 1, Actions: 1 + integer(args["scrollSteps"]), Status: resp.StatusCode}, e
}
func browserTarget() Target {
	a := Target{Name: "Example", Platform: "browser_rendered_html", EndpointVariant: "browser_rendered_html_v1", BrowserStaticVariant: "server_rendered_links", BrowserWaitSelector: "a.job", BrowserIdentitySelector: "title", BrowserIdentityRegex: "Example", ListingURL: "https://jobs.example.test/jobs", AllowedApplyHosts: []string{"jobs.example.test"}, ListingSelector: "a.job", JobCardSelector: "a.job", DetailLinkSelector: ":self", TitleSelector: ":self", ExternalIDRegex: `/jobs/(\d+)$`, MaxPages: 1, SinglePageCollection: true}
	a.defaults(false)
	return a
}

const browserBody = `<html><head><title>Example</title></head><body><a class="job" href="/jobs/123">Engineer</a></body></html>`

func TestRenderedIdentity(t *testing.T) {
	for _, mut := range []func(*Target, *string, *string){
		func(a *Target, link, body *string) { *link = "https://other.test/jobs" },
		func(a *Target, link, body *string) { *link = "https://jobs.example.test/home" },
		func(a *Target, link, body *string) { *link = "https://jobs.example.test/login" },
		func(a *Target, link, body *string) {
			*body = "<html><title>Example</title><body>Verify you are human</body></html>"
		},
		func(a *Target, link, body *string) { *body = "<html><title>Example</title><title>Other</title></html>" },
		func(a *Target, link, body *string) { *body = "<html><title>Example</title>" },
		func(a *Target, link, body *string) { a.MaxResponseBytes = 20 },
		func(a *Target, link, body *string) { a.BrowserScrollSteps = 1; a.ProtocolRequestBudget = 1 },
	} {
		a := browserTarget()
		link, body := a.ListingURL, browserBody
		mut(&a, &link, &body)
		s := newScan(t.Context(), a, nil, nil)
		s.browser = renderedReplay{func(r *http.Request) (*http.Response, error) {
			dest, _ := http.NewRequest("GET", link, nil)
			return reply(dest, 200, body), nil
		}}
		s.collect(browserHTML)
		if s.Authoritative() || len(s.Jobs) > 0 || s.Requests != 1 {
			t.Fatal(s.Result)
		}
	}
}

func workerDouble(t *testing.T, source string) *Worker {
	t.Helper()
	path := filepath.Join(t.TempDir(), "worker.mjs")
	code := `import { createInterface } from 'node:readline'
 for await(const line of createInterface({ input:process.stdin })){
  const {id,args,op}=JSON.parse(line)
  const emit=v=>console.log(JSON.stringify({id,v:1,...v}))
  const reply={type:'result',ok:true,requests:0,actions:0,status:0,data:{}}
 ` + source + `
 }
 `
	if e := os.WriteFile(path, []byte(code), 0600); e != nil {
		t.Fatal(e)
	}
	w := &Worker{Script: path}
	t.Cleanup(func() { _ = w.Close() })
	return w
}
func TestWorkerFraming(t *testing.T) {
	for _, source := range []string{
		`emit({...reply,id:'other'})`,
		`emit({...reply,v:0})`,
		`emit({...reply,requests:1})`,
		`emit({type:'dispatch',ordinal:2})`,
		`emit({...reply,ok:false})`,
		`console.log("diagnostics on stdout")`,
		`process.exit(2)`,
	} {
		w := workerDouble(t, source)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		_, e := w.call(ctx, "sample", Object{}, nil)
		cancel()
		if !errors.Is(e, errProtocol) {
			t.Errorf("%s: %v", source, e)
		}
	}
}
func TestWorkerCancellation(t *testing.T) {
	w := workerDouble(t, `emit({type:'dispatch',ordinal:1});await new Promise(resolve=>setTimeout(resolve,12000))`)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	n := 0
	_, e := w.call(ctx, "render", Object{}, func() { n++; cancel() })
	if !errors.Is(e, context.Canceled) || n != 1 || w.cmd != nil {
		t.Fatal(n, e)
	}
	w = workerDouble(t, `await new Promise(resolve=>setTimeout(resolve,12000))`)
	ctx, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	if _, e = w.call(ctx, "render", Object{}, nil); !errors.Is(e, context.DeadlineExceeded) || w.cmd != nil {
		t.Fatal(e)
	}
}
func TestWorkerRoundTrip(t *testing.T) {
	w := workerDouble(t, `if(op==='render'){
   emit({type:'dispatch',ordinal:1})
   emit({type:'dispatch',ordinal:2})
   emit({...reply,requests:2,status:200,actions:1+args.scrollSteps,data:{html:`+compact(browserBody)+`,finalURL:args.url}})
  }else{emit(reply)}`)
	a := browserTarget()
	a.BrowserScrollSteps = 2
	s := newScan(t.Context(), a, nil, nil)
	s.browser = w
	s.collect(browserHTML)
	if !s.Authoritative() || len(s.Jobs) != 1 || s.Requests != 2 || s.Actions != 3 || s.PagesCompleted != 1 {
		t.Fatal(s.Result)
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
}

func TestWorkerInvalidInput(t *testing.T) {
	w := &Worker{Script: "../../browser/worker.mjs"}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	f, e := w.call(ctx, "render", Object{"session": "offline", "url": "file:///local"}, nil)
	if !errors.Is(e, errProtocol) || f.Error == nil || f.Error.Code != "invalid_request" {
		t.Fatal(e, f)
	}
	if e = w.Close(); e != nil {
		t.Fatal(e)
	}
}
