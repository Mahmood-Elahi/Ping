package ping

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

type report struct {
	Results  []Result
	Brands   []brandMapping
	Original Object
}

func (r Result) coverage() Object {
	t := r.Target
	pagination := "unproven"
	switch {
	case r.Conflict:
		pagination = "conflicting"
	case r.Malformed:
		pagination = "malformed"
	case r.Complete:
		pagination = "proven"
	}
	var message, remediation any
	if r.State == "failed" {
		message, remediation = r.ErrorType, "Review source identity, response and pagination evidence."
		if r.Status == "manual_review_required" {
			message, remediation = "Manual review required for platform: "+t.Platform, "Add a reusable adapter or verify this company manually."
		}
	}
	return Object{
		"company": t.Name, "source_scope": t.SourceScope, "source_scope_key": t.ScopeKey(), "platform": t.Platform,
		"slug": null(t.Slug), "tenant": null(t.Tenant), "site_id": null(t.SiteID), "site_ids": nonNil(t.SiteIDs),
		"status": r.Status, "fetched_count": len(r.Jobs), "scan_complete": r.Complete, "scan_health": r.State,
		"scan_completeness_reason": r.Reason, "total_available": r.Total, "authoritative_total_present": r.Declared,
		"pages_requested": r.PagesRequested, "pages_completed": r.PagesCompleted, "stop_reason": r.Stop, "safety_limit_reached": r.Limited,
		"terminal_evidence_type": null(r.Terminal), "terminal_evidence_value": r.Value, "has_more": r.More,
		"next_url_present": r.NextURL, "next_cursor_present": r.NextCursor, "next_page": r.NextPage,
		"page_count": r.PageCount, "result_count": r.ResultCount, "end_index": r.EndIndex,
		"disabled_next_control": r.Disabled, "explicit_final_page": r.FinalPage, "terminal_page_observed": r.TerminalPage,
		"complete_collection_response": r.Atomic, "scan_state": r.State, "authoritative_for_absence": r.Authoritative(),
		"can_reconcile_absence": r.Authoritative(), "inventory_authority": t.InventoryAuthority, "positive_inventory_usable": r.Usable,
		"crawl_mode": r.Mode, "result_authority": r.Authority, "source_health_code": r.Health, "source_activation_state": t.SourceActivation,
		"jobs_collected": len(r.Jobs), "inventory_items_collected": len(r.Inventory), "hydrated_items": len(r.Jobs),
		"unreadable_items": r.Unreadable, "rejected_items": r.RejectedItems, "inventory_complete": r.InventoryComplete, "hydration_complete": r.Hydrated,
		"original_configured_url": null(r.OriginalURL), "final_url": null(r.FinalURL), "final_host": null(r.FinalHost),
		"redirect_count": r.Redirects, "host_remained_approved": r.Approved, "source_identity_status": first(r.Identity, "unproven"),
		"rejected_record_count": r.Rejected, "collection_changed_during_scan": r.Changed, "detail_requests_coupled": r.Coupled,
		"pagination_evidence_status": pagination, "pagination_evidence_conflicting": r.Conflict, "pagination_evidence_malformed": r.Malformed,
		"pagination_evidence_diagnostics": nonNil(r.Diagnostics), "matched_count": len(r.Matches), "exclusion_counts": r.Exclusions,
		"error": message, "error_type": null(r.ErrorType), "remediation": remediation,
	}
}
func (r report) coverage() []Object {
	out := make([]Object, 0, len(r.Results)+len(r.Brands))
	parents := map[string]Result{}
	for _, result := range r.Results {
		out = append(out, result.coverage())
		name := fold(result.Target.Name)
		if _, exists := parents[name]; !exists || result.Target.SourceScope == "default" {
			parents[name] = result
		}
	}
	for _, b := range r.Brands {
		parent, ok := parents[fold(b.Parent)]
		n := 0
		for _, j := range parent.Jobs {
			if contains(b.Child, j.Brands...) {
				n++
			}
		}
		status, scan := "covered_via_parent_source", parent.Status
		var message, code any
		warnings := []string{}
		switch {
		case !ok:
			status, scan = "parent_source_not_configured", "not_scanned"
			warnings = append(warnings, "Canonical parent source is not present in this registry.")
		case scan == "failed_technical":
			status = "parent_failed_technical"
			message, code = parent.coverage()["error"], "inherited_parent_failure"
			warnings = append(warnings, "Mapping inherited the canonical parent's technical failure.")
		case n == 0:
			status = "mapped_no_current_jobs"
			warnings = append(warnings, "Parent scan succeeded with zero exact mapped jobs.")
		}
		out = append(out, Object{"company": b.Child, "platform": b.Source, "status": status, "fetched_count": len(parent.Jobs), "matched_count": n,
			"mapped_jobs": n, "coverage_relationship": "parent_company_source", "canonical_parent": b.Parent, "parent_source": b.Source,
			"parent_scan_status": scan, "mapping_enabled": true, "match_field": b.Field, "match_type": "exact_normalized", "accepted_values": b.Values,
			"error": message, "error_type": code, "remediation": nil, "warnings": warnings})
	}
	return out
}
func (r report) jobs(matched bool) []Job {
	var out []Job
	for _, result := range r.Results {
		if matched {
			out = append(out, result.Matches...)
		} else {
			out = append(out, result.Jobs...)
		}
	}
	return out
}
func rowsOf(jobs []Job) []Object {
	rows := make([]Object, len(jobs))
	for i, j := range jobs {
		rows[i] = j.fields()
	}
	return rows
}
func (r report) fields() Object {
	companies := map[string]bool{}
	scopes := map[string]bool{}
	for _, s := range r.Results {
		companies[fold(s.Target.Name)] = true
		scopes[s.Target.ScopeKey()] = true
	}
	jobs := rowsOf(r.jobs(true))
	return Object{"total_companies": len(companies), "configured_sources": len(r.Results), "source_scopes": len(scopes),
		"canonical_sources_checked": len(r.Results), "mapped_child_brands": len(r.Brands), "original_coverage": r.Original,
		"total_jobs": len(jobs), "coverage": r.coverage(), "jobs": jobs}
}
func (r report) healthSummary() Object {
	states := map[string]int{}
	codes := map[string]int{}
	expected := 0
	for _, s := range r.Results {
		states[s.State]++
		codes[s.Health]++
		if s.State == "incomplete" && s.Health == discovery {
			expected++
		}
	}
	status := "degraded"
	if states["incomplete"] == expected && states["failed"] == 0 {
		status = "healthy"
	} else if states["complete"] == 0 && states["failed"] > 0 {
		status = "failed"
	}
	return Object{"process_status": "succeeded", "coverage_health": status, "complete": states["complete"], "failed": states["failed"], "incomplete": states["incomplete"], "healthy_discovery_only": expected, "by_health_code": codes}
}
func (r report) healthRows(previous map[string]Health, now time.Time) []Health {
	rows := []Health{}
	for _, s := range r.Results {
		if h, ok := previous[s.Target.HealthKey()].next(s, now); ok {
			rows = append(rows, h)
		}
	}
	return rows
}
func (r report) rolling(previous map[string]Health, now time.Time) map[string]int {
	result := map[string]int{}
	for _, scope := range []string{"sources", "workday"} {
		for _, prefix := range []string{"configured_", "authoritative_", "rolling_authoritative_"} {
			result[prefix+scope] = 0
		}
	}
	for _, s := range r.Results {
		success := previous[s.Target.HealthKey()].Success
		for _, scope := range []string{"sources", "workday"} {
			if scope == "workday" && s.Target.Family() != scope {
				continue
			}
			result["configured_"+scope]++
			if s.Authoritative() {
				result["authoritative_"+scope]++
			}
			if s.Authoritative() || success != nil && success.After(now.Add(-24*time.Hour)) && !success.After(now) {
				result["rolling_authoritative_"+scope]++
			}
		}
	}
	return result
}
func (r Result) protectedKeys() []string {
	keys := []string{}
	if r.Authoritative() {
		for _, it := range r.Inventory {
			keys = append(keys, externalKey(it.Source, it.ID))
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}
func (r report) evidence() absenceEvidence {
	proof := absenceEvidence{map[string]bool{}, map[string]bool{}}
	for _, s := range r.Results {
		if !s.Authoritative() {
			continue
		}
		proof.complete[s.Target.ScopeKey()] = true
		for _, key := range s.protectedKeys() {
			proof.protected[key] = true
		}
	}
	return proof
}
func lifecycleRows(jobs []Job, current map[string]Object) ([]Object, error) {
	rows := []Object{}
	seen := map[[2]string]bool{}
	for _, j := range jobs {
		key, err := j.Key()
		if err != nil {
			return nil, err
		}
		scope, err := scopeKey(j.Company, j.Scope)
		if err != nil {
			return nil, err
		}
		id := [2]string{key, scope}
		if seen[id] {
			continue
		}
		seen[id] = true
		m := j.fields()
		if current != nil {
			if current[key] == nil {
				return nil, fmt.Errorf("missing lifecycle row for %s", key)
			}
			maps.Copy(m, current[key])
		}
		rows = append(rows, m)
	}
	return rows, nil
}

func publicReason(r Result) string {
	if r.State == "complete" {
		return "complete"
	}
	if strings.HasPrefix(r.Stop, "workday_lane_") && matches(`^workday_lane_(?:host_cooldown|deadline|post_budget|probe_budget|unverified_identity|board_time_estimate|board_post_estimate|probe_429_stop|pause_budget|recovery_reserve)$`, r.Stop) {
		return r.Stop
	}
	tokens := strings.Join([]string{r.Health, r.Stop, r.ErrorType, r.Reason}, " ")
	for _, v := range []string{"workday_recovery_deferred", "workday_recovery_identity_unavailable", "rate_limit_backpressure", "rate_limit_wait"} {
		if strings.Contains(tokens, v) {
			return v
		}
	}
	for _, row := range [][2]string{{"cooldown", "cooldown_skipped"}, {"discovery_only", "discovery_only"}, {"timeout|timed_out", "timeout"}, {"429|rate_limit", "rate_limited"}, {"safety_limit|requires_partition|max_page", "pagination_safety_limit"}, {"collection_changed|mutation", "collection_changed"}, {"manual_review", "manual_review_required"}, {"not_implemented|unsupported", "unsupported_source"}, {"authentication|blocked|captcha|challenge", "access_blocked"}, {"browser", "browser_failure"}, {"transient_upstream_http", "transient_http_failure"}, {"identity|redirect|host_mismatch", "source_identity_failure"}, {"inventory|hydration|item_failure|accounting", "inventory_accounting_failure"}, {"malformed|schema|invalid_response|unexpected_response", "invalid_response"}, {"terminal|pagination_unproven|unproven_empty|not_established|exhaustion_not_proven", "missing_terminal_evidence"}} {
		if matches(row[0], tokens) {
			return row[1]
		}
	}
	return "other"
}
