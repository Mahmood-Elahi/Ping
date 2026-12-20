package ping

import (
	"strings"
	"time"
)

// Workday requests share a single lane. Measure dispatch gaps at the point
// where the request budget has already been charged, including failed sends.
func (th *throttle) startPost(host string, now time.Time) Object {
	th.mu.Lock()
	defer th.mu.Unlock()
	if th.hostStarts == nil {
		th.hostStarts = map[string]time.Time{}
		th.firstPost = now
	}
	gap := func(t time.Time) any {
		if t.IsZero() {
			return nil
		}
		return rounded(max(0, now.Sub(t).Seconds()), 3)
	}
	th.sequence++
	row := Object{"sequence": th.sequence, "host_id": digest(host)[:16], "start_seconds": gap(th.firstPost), "gap_seconds": gap(th.lastPost), "host_gap_seconds": gap(th.hostStarts[host])}
	th.hostStarts[host], th.lastPost = now, now
	return row
}

func (s *scan) finishPost(m Object, start time.Time, r response, err error) {
	now := s.clock()
	m["latency_seconds"] = rounded(max(0, now.Sub(start).Seconds()), 3)
	m["status"], m["cooldown_until"], m["retry_after"], m["retry_after_seconds"] = nil, nil, "missing", nil
	if r.status > 0 {
		s.PostResponses++
		m["status"] = r.status
		if r.status >= 400 {
			s.PostFailures++
		}
		if r.status == 429 {
			s.Post429++
		}
		if r.status == 429 || r.status == 503 {
			m["cooldown_until"] = s.RetryAt
		}
	} else if err != nil {
		s.PostErrors++
	}
	if delay := r.header.Get("Retry-After"); delay != "" {
		m["retry_after"] = "invalid"
		if t := retryAt(delay, now); t != nil {
			if t.Unix() == 253402300799 {
				m["retry_after"] = "out_of_range"
			} else {
				m["retry_after"], m["retry_after_seconds"] = "parsed", rounded(max(0, t.Sub(now).Seconds()), 3)
			}
		}
	}
	s.emit("workday_post", m)
}

func (r Result) failureReceipt() Object {
	family := r.Target.Family()
	if r.State == "complete" || !contains(family, "adp", "browser_rendered_html", "peoplesoft", "phenom", "sap_successfactors", "static_html", "workday") {
		return nil
	}
	stage, detail, exception := "unknown", "other", "none"
	if r.State == "failed" {
		exception = "adapter_error"
	}
	switch {
	case r.Status == "cooldown_skipped":
		stage, detail = "admission", "admission"
	case r.HTTPStatus >= 400:
		stage, detail, exception = r.lastStage, "http_failure", "http_error"
	case r.Changed:
		stage, detail = "pagination", "collection_mutation"
	case r.Repeated:
		stage, detail = "pagination", "repeated_window"
	case r.Limited:
		stage, detail = "pagination", "safety_limit"
	case r.Health == identityFailure:
		stage, detail = "identity", "missing_identity"
	case r.Health == temporary:
		stage, detail, exception = r.lastStage, "transport_failure", "request_error"
	case r.Malformed || r.Health == malformed || r.Health == badRecords:
		stage, detail = "normalization", "invalid_response"
	case r.Conflict || r.Rejected > 0 || r.Unreadable > 0:
		stage, detail = "reconciliation", "inventory_mismatch"
	case !r.Complete:
		stage, detail = "pagination", "missing_terminal"
	}
	if stage == "" {
		stage = "unknown"
	}
	var http any
	if r.lastStage != "" {
		var status any
		if r.HTTPStatus >= 100 && r.HTTPStatus <= 599 {
			status = r.HTTPStatus
		}
		http = Object{"status": status, "method": r.lastMethod, "position": r.lastPosition, "structure": nil, "stage": r.lastStage}
	}
	inventory := Object{}
	coverage := r.coverage()
	for _, k := range strings.Fields("pages_requested pages_completed total_available jobs_collected inventory_items_collected hydrated_items unreadable_items rejected_items rejected_record_count") {
		inventory[k] = coverage[k]
	}
	if r.Total != nil && (*r.Total < 0 || *r.Total > 20000000) {
		inventory["total_available"] = nil
	}
	rejections := []string{}
	if r.Rejected > 0 {
		rejections = append(rejections, detail)
	}
	return Object{"adapter": family, "stage": stage, "exception": exception, "detail": detail, "inventory": inventory, "http": http, "restart_count": r.Restarts, "mutation": nil, "replacement_mutation": nil, "rejections": rejections}
}
