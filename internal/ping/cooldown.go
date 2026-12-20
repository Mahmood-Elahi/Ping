package ping

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Health struct {
	Key            string     `json:"source_key"`
	Company        string     `json:"company"`
	Scope          string     `json:"source_scope"`
	Platform       string     `json:"platform"`
	Streak         int        `json:"consecutive_transient_failures"`
	Until          *time.Time `json:"cooldown_until"`
	Classification *string    `json:"last_failure_classification"`
	Success        *time.Time `json:"last_successful_authoritative_inventory"`
	Updated        time.Time  `json:"updated_at"`
}

func (h Health) active(now time.Time) bool { return h.Until != nil && h.Until.After(now) }
func (h Health) next(r Result, now time.Time) (Health, bool) {
	if r.Health == "cooldown_skipped" || r.Stop == "rate_limit_backpressure" {
		return h, false
	}
	t := r.Target
	h.Key = t.HealthKey()
	h.Company = t.Name
	h.Platform = t.Platform
	h.Scope = t.SourceScope
	h.Updated = now
	hold := func(d *time.Time) {
		if d != nil && (h.Until == nil || d.After(*h.Until)) {
			h.Until = d
		}
	}
	switch {
	case r.Authoritative(), r.Health == discovery:
		h.Streak = 0
		h.Until = nil
		h.Classification = nil
		if r.Authoritative() {
			h.Success = &now
		}
	case r.Stop == "rate_limit_wait":
		hold(r.RetryAt)
	case !r.Limited && r.Health == temporary:
		h.Streak++
		h.Classification = ptr("transient_transport")
		if !h.active(now) {
			h.Until = nil
		}
		if h.Streak >= 3 {
			hold(ptr(now.Add(6 * time.Hour << min(h.Streak-3, 2))))
		}
		hold(r.RetryAt)
	default:
		if h.Classification == nil {
			h.Classification = ptr("non_transient")
		}
	}
	return h, true
}

type throttle struct {
	sequence            int
	firstPost, lastPost time.Time
	hostStarts          map[string]time.Time
	mu                  sync.Mutex
	holds, signals      map[string]time.Time
	paused, paced, next time.Time
}

func newThrottle() *throttle {
	return &throttle{holds: map[string]time.Time{}, signals: map[string]time.Time{}}
}
func retryAt(s string, now time.Time) *time.Time {
	s = strings.TrimSpace(s)
	if s != "" && strings.Trim(s, "0123456789") == "" {
		n, e := strconv.ParseUint(s, 10, 64)
		if e != nil || n > uint64(253402300799-now.Unix()) {
			return ptr(time.Unix(253402300799, 0).UTC())
		}
		return ptr(time.Unix(now.Unix()+int64(n), int64(now.Nanosecond())).UTC())
	}
	if d, e := http.ParseTime(s); e == nil {
		if d.Before(now) {
			return &now
		}
		return &d
	}
	return nil
}
func (th *throttle) signal(host string, status int, header string, now time.Time) *time.Time {
	th.mu.Lock()
	defer th.mu.Unlock()
	d := retryAt(header, now)
	if status == 429 {
		if d == nil {
			d = ptr(now.Add(time.Minute))
		}
		for h, t := range th.signals {
			if now.Sub(t) >= time.Minute {
				delete(th.signals, h)
			}
		}
		th.signals[host] = now
		if len(th.signals) >= 2 {
			th.paused = now.Add(time.Minute)
			th.paced = th.paused.Add(time.Minute)
		}
	}
	if d == nil {
		return nil
	}
	if d.After(th.holds[host]) {
		th.holds[host] = *d
	}
	return ptr(th.holds[host])
}
func (th *throttle) admit(ctx context.Context, host string, clock func() time.Time, wait func(context.Context, time.Duration) error) (*time.Time, error) {
	for {
		th.mu.Lock()
		now := clock()
		if until := th.holds[host]; now.Before(until) {
			th.mu.Unlock()
			return &until, errHold
		}
		if now.Before(th.paused) {
			th.mu.Unlock()
			return nil, errPause
		}
		d := th.next.Sub(now)
		if d <= 0 {
			spacing := time.Second
			if now.Before(th.paced) {
				spacing *= 3
			}
			th.next = now.Add(spacing)
			th.mu.Unlock()
			return nil, nil
		}
		th.mu.Unlock()
		if e := wait(ctx, d); e != nil {
			return nil, e
		}
	}
}
