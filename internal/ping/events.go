package ping

import (
	"context"
	"errors"
	"io"
	"maps"
	"strings"
	"time"
	"unicode/utf8"
)

// The public channel is generated from known counters and enums. Never put
// an upstream message, row, URL, arbitrary error or CLI argument here.
type events struct {
	stream   io.Writer
	receipts *receipts
	sent     int
}

func (e *events) send(kind string, m Object) {
	if e.sent >= 2048 || e.stream == nil && e.receipts == nil {
		return
	}
	item := maps.Clone(m)
	item["type"], item["v"] = kind, 1
	raw := compact(item) + "\n"
	if len(raw) > 4096 || strings.Contains(raw, "::") || strings.Contains(raw, "##[") {
		return
	}
	e.sent++
	e.receipts.public(kind, item)
	if e.stream != nil {
		_, _ = io.WriteString(e.stream, raw)
	}
}

func publicFailure(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var se *serviceError
	if errors.As(err, &se) {
		switch {
		case se.timeout:
			return "timeout"
		case se.status == 0:
			return "connection_failure"
		case se.status >= 500:
			return "http_server_failure"
		case se.status == 403 || se.status == 401:
			return "authentication_failure"
		default:
			return "http_client_failure"
		}
	}
	return "internal_failure"
}
func (e *events) stage(name string, fn func() error) error {
	row := Object{"stage": name, "status": "started", "duration_seconds": nil, "failure_category": nil}
	if fn == nil {
		row["status"], row["duration_seconds"] = "skipped", 0
		e.send("stage", row)
		return nil
	}
	e.send("stage", row)
	start := time.Now()
	err := fn()
	row["duration_seconds"], row["status"] = elapsed(start), "succeeded"
	if err != nil {
		row["status"], row["failure_category"] = "failed", publicFailure(err)
	}
	e.send("stage", row)
	return err
}
func elapsed(start time.Time) float64 { return rounded(time.Since(start).Seconds(), 3) }
func publicCompany(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= 120 && !re(`[\p{C}\p{Zl}\p{Zp}]|::|##\[`).MatchString(s)
}
func (e *events) company(_ int, r Result) {
	if !publicCompany(r.Target.Name) || !contains(r.State, "complete", "incomplete", "failed") {
		return
	}
	if r.pcsx[0] != nil {
		e.send("eightfold_terminal", r.eightfoldEvent())
	}
	if receipt := r.failureReceipt(); receipt != nil {
		e.send("source_failure", Object{"name": r.Target.Name, "evidence": receipt})
	}
	e.send("company", Object{"name": r.Target.Name, "status": r.State, "jobs_fetched": len(r.Jobs), "jobs_retained": len(r.Matches), "reason": publicReason(r)})
}

func (e *events) trialDisabled() {
	m := Object{"evaluated": false, "source": nil, "candidate_retained": false, "worker_ready": false, "dispatch_grants": 0, "observed_posts": 0, "supervisor_stop": nil,
		"enumeration_observed": false, "authoritative_complete": false, "partial_inventory": false, "additional_429": false,
		"stronger_provider_restriction": false, "response_hold_until": nil, "stopping_reason": "not_evaluated"}
	for _, k := range strings.Fields("pause_activated_at pause_until provider_hold_until blocking_hold_until eligible_at readiness_deadline phase_deadline wait_seconds execution_headroom_seconds phase_elapsed_seconds") {
		m[k] = nil
	}
	e.send("workday_post_pause_trial", m)
}

func (e *events) summary(r report, c scanner, start time.Time, finished bool) {
	if e.stream == nil && e.receipts == nil {
		return
	}
	e.send("acquisition_summary", r.acquisition(finished, c.identityGate, c.adaptive != nil, c.states, c.now))
	if !finished {
		return
	}
	s := r.healthSummary()
	n := 0
	retained := 0
	for _, row := range r.Results {
		n += len(row.Jobs)
		retained += len(row.Matches)
	}
	e.send("scan_summary", Object{"configured_companies": len(c.targets), "attempted_companies": len(r.Results), "complete_companies": s["complete"],
		"incomplete_companies": s["incomplete"], "failed_companies": s["failed"], "jobs_fetched": n, "normalized_jobs": n, "retained_jobs": retained,
		"coverage_health": s["coverage_health"], "scan_runtime_seconds": elapsed(start)})
	coverage := Object{}
	for k, v := range r.rolling(c.states, c.now) {
		coverage[k] = v
	}
	e.send("authoritative_coverage", coverage)
}
