package ping

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"sync"
	"time"
)

// Only numeric observations, enumerated values and hashes cross the public
// artifact boundary. Each line is written immediately so an interrupted run
// retains the preceding dispatches.
type receipts struct {
	mu   sync.Mutex
	file *os.File
	err  error
	seq  int
}

func startReceipts(path string, targets []Target, resume bool) (*receipts, error) {
	if path == "" {
		return nil, nil
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	r := &receipts{file: file}
	r.event("run", -1, Object{"configured": len(targets), "resume": resume})
	if !resume {
		for i, t := range targets {
			r.event("configured", i, Object{"key_sha256": digest(t.HealthKey()), "config_sha256": digest(asciiJSON(t.values())), "workday": t.Family() == "workday", "discovery": t.InventoryAuthority == "discovery_only"})
		}
	}
	return r, nil
}
func (r *receipts) event(kind string, index int, row Object) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return
	}
	r.seq++
	row["v"], row["seq"], row["at"], row["event"] = 1, r.seq, timestamp(time.Now()), kind
	if index >= 0 {
		row["source"] = index + 1
	}
	r.err = json.NewEncoder(r.file).Encode(row)
}
func (r *receipts) close() error {
	if r == nil {
		return nil
	}
	err := r.file.Close()
	if r.err != nil {
		return fmt.Errorf("acquisition receipt unavailable: %w", r.err)
	}
	return err
}
func (r *receipts) public(kind string, fields Object) {
	if r == nil || !contains(kind, "stage", "workday_post", "workday_deferral", "acquisition_summary", "scan_summary", "sync_summary", "run_summary", "workday_partition_cost", "workday_partition_leaves", "workday_partition_decision") {
		return
	}
	data := maps.Clone(fields)
	data["v"], data["type"] = 1, kind
	r.event("public", -1, Object{"data": data})
}
func (r *receipts) cooldown(i int, h Health, present bool) {
	if r == nil {
		return
	}
	var updated, streak any
	if present {
		streak = h.Streak
		if !h.Updated.IsZero() {
			updated = timestamp(h.Updated)
		}
	}
	r.event("cooldown", i, Object{"present": present, "invalid_deadline": false, "until": h.Until, "updated": updated, "streak": streak})
}
func (r *receipts) decision(i int, name string, pos int, until *time.Time) {
	r.event("plan", i, Object{"decision": name, "position": pos, "cooldown_until": until})
}
func (r *receipts) plan(order schedule, targets []Target, states map[string]Health, adaptive bool) {
	if r == nil {
		return
	}
	for _, queue := range [][]int{order.workday, slices.Concat(order.other, order.browser)} {
		for n, i := range queue {
			name := "selected"
			if order.admitted[i] {
				name = "admitted"
			}
			if adaptive && targets[i].Family() == "workday" {
				name = "adaptive"
			}
			r.decision(i, name, n+1, states[targets[i].HealthKey()].Until)
		}
	}
	for n, i := range slices.Sorted(maps.Keys(order.deferReason)) {
		name := "overflow"
		if order.deferReason[i] == "workday_recovery_identity_unavailable" {
			name = "excluded"
		}
		r.decision(i, name, n+1, states[targets[i].HealthKey()].Until)
	}
}

func (r *receipts) request(index int, kind string, row Object) {
	if r == nil {
		return
	}
	switch kind {
	case "response", "dispatch":
		r.event(kind, index, row)
	case "workday_post":
		row["source"] = index + 1
		r.public(kind, row)
	}
}
func (s Result) enumeration() any {
	if !s.Invoked {
		return nil
	}
	count := len(s.Inventory)
	if s.Accounted != nil {
		count = *s.Accounted
	}
	if s.continuing() || s.Changed || s.Malformed || s.Conflict || s.Limited || s.Truncated || s.Repeated || s.Declared && (s.Total == nil || *s.Total != count) {
		return false
	}
	if s.Declared || s.Atomic || s.TerminalPage || s.Disabled || s.FinalPage || no(s.More) || no(s.NextURL) || no(s.NextCursor) {
		return true
	}
	return nil
}
func (r *receipts) terminal(index int, s Result) {
	if r == nil {
		return
	}
	enumeration := s.enumeration()
	if s.Invoked {
		r.event("enumerated", index, Object{"confirmed": enumeration})
	}
	evidence := s.Terminal
	if !contains(evidence, "", "authoritative_total", "complete_collection_response", "terminal_page", "workday_traversal", "validated_empty_collection", "search_terms_terminal", "search_terms_exhausted", "explicit_final_page", "disabled_next_control", "has_more_false") {
		evidence = "other"
	}
	authority := s.Authority
	if authority == "authoritative_inventory" && !s.Authoritative() {
		authority = "incomplete"
	}
	identity := s.Identity
	if !contains(identity, "verified", "validated", "failed") {
		identity = "unproven"
	}
	fields := Object{"invoked": s.Invoked, "requests": s.Requests, "listing_posts": s.Posts, "enumeration": enumeration,
		"host_approved": s.Approved, "complete": s.Complete, "state": s.State, "status": s.Status, "reason": publicReason(s), "health": s.Health,
		"identity": identity, "provider_until": s.RetryAt, "deferral": s.Status == "cooldown_skipped", "terminal": null(evidence),
		"continuation": s.continuing(), "authority": authority, "absence": s.Authoritative()}
	coverage := s.coverage()
	for _, k := range []string{"pages_requested", "pages_completed", "page_count", "result_count", "end_index", "total_available", "inventory_items_collected", "hydrated_items", "unreadable_items", "rejected_items", "rejected_record_count", "fetched_count", "redirect_count", "terminal_page_observed", "authoritative_total_present", "inventory_complete", "collection_changed_during_scan", "safety_limit_reached", "pagination_evidence_malformed", "pagination_evidence_conflicting", "complete_collection_response"} {
		fields[k] = coverage[k]
	}
	r.event("terminal", index, fields)
}

func (r report) acquisition(finished, gate, adaptive bool, states map[string]Health, now time.Time) Object {
	posts := map[string]int{"sources": 0, "requests": 0, "http_responses": 0, "http_429": 0, "provider_failures": 0, "transport_failures": 0, "unresolved": 0}
	targets := make([]Target, len(r.Results))
	for i, s := range r.Results {
		targets[i] = s.Target
		if s.Posts > 0 {
			posts["sources"]++
			posts["requests"] += s.Posts
			posts["http_responses"] += s.PostResponses
			posts["http_429"] += s.Post429
			posts["provider_failures"] += s.PostFailures
			posts["transport_failures"] += s.PostErrors
			posts["unresolved"] += max(0, s.Posts-s.PostResponses-s.PostErrors)
		}
	}
	counts := func(wd bool) Object {
		n := map[string]int{}
		for _, s := range r.Results {
			if wd && s.Target.Family() != "workday" {
				continue
			}
			n["configured"]++
			n["represented"]++
			if !contains(s.Stop, "workday_recovery_deferred", "workday_recovery_identity_unavailable") {
				n["selected"]++
			}
			if s.Invoked {
				n["adapter_invoked"]++
				switch s.enumeration() {
				case true:
					n["enumeration_confirmed"]++
				case nil:
					n["enumeration_unavailable"]++
				}
			}
			if s.Authoritative() {
				n["authoritative_complete"]++
			}
			if s.PostResponses > 0 || s.HTTPStatus > 0 {
				n["http_response"]++
			}
			provider := s.PostFailures > 0 || s.HTTPStatus >= 400
			transport := s.PostErrors > 0 || contains(s.ErrorType, "request_error", "request_timeout")
			if provider {
				n["provider_failure"]++
			}
			if transport {
				n["transport_failure"]++
			}
			if !provider && !transport && s.Status == "failed_technical" {
				n["unknown_failure_stage"]++
			}
			if s.Status == "cooldown_skipped" {
				n["internally_deferred"]++
				switch s.Stop {
				case "workday_recovery_deferred":
					n["recovery_overflow"]++
				case "workday_recovery_identity_unavailable":
				case "cooldown_active":
					n["stored_cooldown"]++
				case "rate_limit_wait", "workday_lane_host_cooldown":
					n["provider_hold"]++
				case "rate_limit_backpressure":
					n["request_admission_backpressure"]++
				default:
					n["other_internal_deferral"]++
				}
			}
		}
		out := Object{}
		for _, key := range []string{"configured", "represented", "authoritative_complete", "internally_deferred", "recovery_overflow", "stored_cooldown", "provider_hold", "other_internal_deferral"} {
			out[key] = n[key]
		}
		for _, key := range []string{"selected", "adapter_invoked", "enumeration_confirmed", "enumeration_unavailable", "http_response", "provider_failure", "transport_failure", "unknown_failure_stage", "request_admission_backpressure"} {
			out[key] = n[key]
			if adaptive && n["configured"] > 0 {
				out[key] = nil
			}
		}
		out["enumeration_completed"] = out["enumeration_confirmed"]
		if n["enumeration_unavailable"] > 0 {
			out["enumeration_completed"] = nil
		}
		return out
	}
	wd := counts(true)
	out := Object{"acquisition_version": 1, "scan_finished": finished, "all_sources": counts(false), "workday": wd, "workday_listing_posts": nil}
	if !adaptive && wd["configured"] != 0 {
		out["workday_listing_posts"] = posts
	}
	if gate && !adaptive {
		order := plan(targets, states, now, true, false)
		contacted, blocked := 0, 0
		for i := range order.admitted {
			if r.Results[i].Posts > 0 {
				contacted++
			}
		}
		for _, v := range order.deferReason {
			if v == "workday_recovery_identity_unavailable" {
				blocked++
			}
		}
		overflow := len(order.deferReason) - blocked
		out["acquisition_version"] = 2
		out["workday_recovery"] = Object{"identity_unavailable": blocked, "identity_eligible": len(order.admitted) + overflow, "admitted": len(order.admitted), "overflow": overflow, "admitted_contacted": contacted}
	}
	return out
}
