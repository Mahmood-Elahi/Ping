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
			resp.Header.Set("Retry-After", c.header)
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
