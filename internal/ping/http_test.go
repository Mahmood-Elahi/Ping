package ping

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func reply(req *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: req}
}
func instant(ctx context.Context, d time.Duration) error { return ctx.Err() }
func TestTransport(t *testing.T) {
	for _, c := range []struct {
		status, budget, count int
		header                string
		err                   error
	}{{503, 2, 2, "", nil}, {503, 1, 1, "", errTransient}, {503, 2, 1, "5", errTransient}, {429, 2, 1, "", errTransient}, {302, 2, 1, "", errIdentity}, {404, 2, 1, "", errStale}, {401, 2, 1, "", errBlocked}} {
		n := 0
		s := newScan(t.Context(), Target{MaxResponseBytes: 2, ProtocolRequestBudget: c.budget}, roundTrip(func(r *http.Request) (*http.Response, error) {
			n++
			if n > 1 {
				return reply(r, 200, "{}"), nil
			}
			resp := reply(r, c.status, "")
			if c.header != "" {
				resp.Header.Set("Retry-After", c.header)
			}
			return resp, nil
		}), nil)
		s.wait = instant
		_, e := s.get("https://example.test", nil)
		if !errors.Is(e, c.err) || n != c.count || n != s.Requests {
			t.Fatal(c, e, n)
		}
	}
	s := newScan(t.Context(), Target{MaxResponseBytes: 1, ProtocolRequestBudget: 1}, roundTrip(func(r *http.Request) (*http.Response, error) { return reply(r, 200, "{}"), nil }), nil)
	if _, e := s.get("https://example.test", nil); e != errLimit || !s.Truncated {
		t.Fatal(e)
	}
	if _, e := s.get("https://example.test", nil); e != errLimit || s.Requests != 1 {
		t.Fatal(e)
	}
}
func TestPacing(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	start := now
	th := newThrottle()
	send := func(host string) error {
		_, e := th.admit(t.Context(), host, func() time.Time { return now }, func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil })
		return e
	}
	if send("a") != nil || send("b") != nil || now.Sub(start) != time.Second {
		t.Fatal(now)
	}
	th.signal("a", 429, "3600", now)
	if send("a") != errHold {
		t.Fatal("same host")
	}
	th.signal("b", 429, "", now)
	if send("c") != errPause {
		t.Fatal("cross host")
	}
	now = now.Add(time.Minute)
	if send("c") != nil || send("d") != nil || now.Sub(start) != 64*time.Second {
		t.Fatal(now)
	}
	if retryAt("99999999999999999999999", now).Year() != 9999 {
		t.Fatal("overflow")
	}
	th.signal("d", 503, now.Add(2*time.Minute).Format(http.TimeFormat), now)
	if send("d") != errHold {
		t.Fatal("service hold")
	}
}
func TestHealth(t *testing.T) {
	now := time.Now()
	var h Health
	r := ready()
	r.finalize(errTransient)
	for _, hours := range []int{0, 0, 6, 12, 24, 24} {
		h, _ = h.next(r, now)
		if hours == 0 && h.Until != nil || hours > 0 && (h.Until == nil || h.Until.Sub(now) != time.Duration(hours)*time.Hour) {
			t.Fatal(h)
		}
	}
	r.Stop = errPause.Error()
	if _, ok := h.next(r, now); ok {
		t.Fatal("deferred health write")
	}
	r.Stop = errHold.Error()
	r.RetryAt = ptr(now.Add(48 * time.Hour))
	h, _ = h.next(r, now)
	if h.Streak != 6 || !h.Until.Equal(*r.RetryAt) {
		t.Fatal(h)
	}
	r = ready()
	r.finalize(nil)
	h, _ = h.next(r, now)
	if h.Success == nil || h.Streak != 0 || h.Until != nil {
		t.Fatal(h)
	}
}

func TestLeverDepartmentAuthority(t *testing.T) {
	target := Target{Name: "Example", Platform: "lever", Slug: "example", DepartmentAllowlist: []string{"Corporate"}}
	target.defaults(false)
	posting := func(id, dept string) Object {
		return Object{"id": id, "hostedUrl": "https://jobs.lever.co/example/" + id, "text": "Engineer", "categories": Object{"department": dept}}
	}
	good, other := posting("one", "Corporate"), posting("two", "Other")
	for _, c := range []struct {
		rows  []Object
		valid bool
		jobs  int
	}{
		{[]Object{good}, true, 1}, {[]Object{other}, false, 0}, {[]Object{good, other}, false, 1}, {[]Object{posting("three", "")}, false, 0},
	} {
		s := newScan(t.Context(), target, roundTrip(func(req *http.Request) (*http.Response, error) {
			if req.URL.Query().Get("department") != "Corporate" {
				t.Fatal(req.URL)
			}
			return reply(req, 200, compact(c.rows)), nil
		}), nil)
		s.collect(lever)
		if s.Authoritative() != c.valid || s.ScopeUnproven == c.valid || len(s.Jobs) != c.jobs {
			t.Fatal(s.Health, s.ScopeUnproven, len(s.Jobs))
		}
	}
	for _, link := range []string{"https://other.jobs.lever.co/example/one", "https://jobs.lever.co/example/one/other", "https://jobs.lever.co/example/one;other"} {
		good["hostedUrl"] = link
		s := newScan(t.Context(), target, roundTrip(func(req *http.Request) (*http.Response, error) { return reply(req, 200, compact([]Object{good})), nil }), nil)
		s.collect(lever)
		if s.Health != identityFailure || s.Authoritative() {
			t.Fatal(link, s.Health)
		}
	}
}

func TestProviderHold(t *testing.T) {
	for _, family := range []string{"greenhouse", "lever", "eightfold", "icims", "mcloud_cws", "sap_successfactors", "adp", "ashby"} {
		for _, status := range []int{200, 302, 429, 503} {
			target := Target{Platform: family, EndpointVariant: "posting_api_v1"}
			target.defaults(false)
			s := newScan(t.Context(), target, roundTrip(func(req *http.Request) (*http.Response, error) {
				r := reply(req, status, "[]")
				if status == 200 {
					r.Header.Set("Retry-After", "60")
				} else if status != 429 {
					r.Header["retry-after"] = []string{""}
				}
				return r, nil
			}), nil)
			s.wait = instant
			s.collect(func(s *scan) error {
				if _, e := s.get("https://example.test", nil); e != errTransient {
					t.Fatal(family, status, e)
				}
				if _, e := s.detail("https://example.test/detail"); e != errPause {
					t.Fatal(family, status, e)
				}
				s.verified()
				s.atomic()
				return nil
			})
			if s.Authoritative() || s.Health != temporary || s.Requests != 1 || s.PagesCompleted != 0 {
				t.Fatal(family, status, s.Health, s.Requests)
			}
		}
	}
}

func TestMCloudResponseIdentity(t *testing.T) {
	for _, mode := range []string{"filtered", "history", "redirect"} {
		target := Target{Platform: "mcloud_cws"}
		target.defaults(false)
		s := newScan(t.Context(), target, roundTrip(func(req *http.Request) (*http.Response, error) {
			r := reply(req, 200, "{}")
			switch mode {
			case "filtered":
				req.URL.RawQuery += "&department=Sales"
			case "history":
				req.Response = &http.Response{StatusCode: 302}
			case "redirect":
				r.StatusCode = 302
				r.Header.Set("Location", "/other")
			}
			return r, nil
		}), nil)
		if _, err := s.get("https://example.test/search", Object{"page": 1}); err != errIdentity || s.Requests != 1 {
			t.Fatal(mode, err)
		}
	}
}
