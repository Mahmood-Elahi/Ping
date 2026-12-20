package ping

import (
	"slices"
	"strings"
	"time"
)

func (r Result) eightfoldEvent() Object {
	final := r.pcsx[r.Restarts]
	stop := field(final, "stop_reason")
	if r.Complete {
		stop = "reported_total_reached"
	} else if final["interrupted_stage"] != nil {
		stop = "adapter_error_after_progress"
	}
	var enumeration any
	if final["first_page_total"] != nil {
		enumeration = contains(field(final, "stop_reason"), "total_jobs_reached", "validated_zero_jobs")
	}
	return Object{"name": r.Target.Name, "initial": r.pcsx[0], "replacement": r.pcsx[1], "restarted": r.Restarts == 1, "enumeration_complete": enumeration, "inventory_items": len(r.Inventory), "jobs_collected": len(r.Jobs), "jobs_retained": len(r.Matches), "stop_reason": stop, "coverage": r.State, "absence_authority": r.Authoritative()}
}

// A counted PCSx traversal can expand only for a reachable total. The
// replacement shares the original absolute page and physical request budgets.
func eightfold(s *scan) error {
	t := s.Target
	h := host(t.EndpointURL)
	if t.EndpointVariant != "pcsx" || len(t.OrganizationID) > 253 || !matches(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`, t.OrganizationID) || strings.TrimRight(t.CareersURL, "/") != "https://"+h+"/careers" || t.EndpointURL != "https://"+h+"/api/pcsx/search" {
		return errIdentity
	}
	if t.MaxPages < 1 || t.MaxPages > 5 {
		return errLimit
	}
	start, prior := s.Requests, s.PagesRequested
	maxPages, maxJobs := t.MaxPages, 10*t.MaxPages
	budget := Object{"normal_pages": maxPages, "normal_jobs": maxJobs, "adaptive_extra_pages": 10, "listing_only_extra_pages": 1000, "absolute_pages": 1000, "absolute_jobs": 20000, "shared_pages_at_start": 1000 - prior, "attempts_per_page": 2, "effective_pages": nil, "effective_jobs": nil}
	expansion := Object{"projected_pages": nil, "first_stage": "not_reached", "listing_only": "not_reached", "shared_pages_constrained": false}
	m := Object{"budget": budget, "expansion": expansion, "first_page_total": nil, "last_observed_total": nil, "positions_walked": nil, "pages_completed": 0, "mutated": false, "first_mutation": nil, "page_anomaly": nil, "overlapping_ids": 0, "stop_reason": "not_started", "interrupted_stage": nil, "terminal_detail": nil}
	s.pcsx[s.Restarts] = m
	defer func() {
		m["normalized_jobs"], m["get_attempts"], m["pages_requested"] = len(s.Jobs), s.Requests-start, s.PagesRequested-prior
	}()
	seen := map[string]Job{}
	windows := map[string]bool{}
	for off := 0; ; off += 10 {
		if s.PagesRequested >= 1000 || s.PagesRequested-prior >= maxPages {
			m["stop_reason"] = "maximum_pages_reached"
			expansion["shared_pages_constrained"] = 1000-prior < maxPages
			return errLimit
		}
		if off > 0 {
			if err := s.wait(s.ctx, 200*time.Millisecond); err != nil {
				return err
			}
		}
		m["interrupted_stage"] = "request"
		r, err := s.get(t.EndpointURL, Object{"domain": t.OrganizationID, "query": "", "location": "", "start": off})
		if err != nil {
			return err
		}
		m["interrupted_stage"] = "response_validation"
		body, err := r.object()
		rows, n := array(at(body, "data.positions")), integer(at(body, "data.count"))
		if err != nil || integer(body["status"]) != 200 || rows == nil || len(rows) > 10 || n < 0 || n > 20000000 || n == 0 && len(rows) > 0 {
			return errSchema
		}
		ids := make([]string, len(rows))
		for i, v := range rows {
			if obj(v) == nil {
				return errSchema
			}
			ids[i] = field(v, "atsJobId", "displayJobId", "id", "positionUrl")
		}
		page := off/10 + 1
		m["interrupted_stage"], m["pages_completed"], m["positions_walked"], m["last_observed_total"] = nil, page, off+len(rows), n
		if off == 0 {
			m["first_page_total"] = n
		}
		projected := page + (max(0, n-off-len(rows))+9)/10
		expansion["projected_pages"] = projected
		switch {
		case n > 20000:
			expansion["first_stage"], expansion["listing_only"] = "absolute_job_ceiling", "absolute_job_ceiling"
		case projected > 1000:
			expansion["first_stage"], expansion["listing_only"] = "absolute_page_ceiling", "absolute_page_ceiling"
		case projected > t.MaxPages+10:
			expansion["first_stage"], expansion["listing_only"] = "adaptive_page_allowance", "granted"
		case projected > t.MaxPages:
			expansion["first_stage"], expansion["listing_only"] = "granted", "eligible_first_stage_granted"
		default:
			expansion["first_stage"], expansion["listing_only"] = "unnecessary", "unnecessary"
		}
		if projected <= 1000 && n <= 20000 {
			maxPages, maxJobs = max(t.MaxPages, projected), max(t.MaxPages*10, n)
		}
		budget["effective_pages"], budget["effective_jobs"] = maxPages, maxJobs
		mutation := func(kind string, before, after any) error {
			m["mutated"], m["stop_reason"], m["terminal_detail"] = true, "collection_changed_during_scan", "collection_mutation_detected"
			m["first_mutation"] = Object{"offset": off, "invariant": kind, "previous_total": before, "observed_total": after}
			return errMutation
		}
		if s.total(n) != nil {
			expansion["listing_only"] = "collection_changed"
			return mutation("reported_total_changed", *s.Total, n)
		}
		anomaly := func(kind string, count int) error {
			m["stop_reason"] = kind
			m["page_anomaly"] = Object{"kind": kind, "count": count, "offset": off}
			return errRecord
		}
		slices.Sort(ids)
		if size := len(slices.Compact(ids)); size < len(rows) {
			return anomaly("duplicate_stable_ids", len(rows)-size)
		}
		key := compact(ids)
		if windows[key] {
			return anomaly("repeated_page", len(rows))
		}
		windows[key] = true
		if off+len(rows) > n {
			return errConflict
		}
		m["interrupted_stage"] = "normalization"
		for _, v := range rows {
			j, err := t.eightfoldJob(obj(v))
			if err != nil {
				return err
			}
			k := fold(j.ID)
			if prev, ok := seen[k]; ok {
				m["interrupted_stage"] = nil
				if prev.URL != j.URL || prev.Title != j.Title || prev.Location != j.Location {
					return anomaly("conflicting_repeated_job_id", 1)
				}
				m["overlapping_ids"] = 1
				return mutation("overlapping_stable_ids", nil, nil)
			}
			seen[k] = j
			if err = s.add(j); err != nil {
				return err
			}
		}
		m["interrupted_stage"] = nil
		s.verified()
		if len(s.Jobs) == n {
			m["stop_reason"] = "total_jobs_reached"
			if n == 0 {
				m["stop_reason"] = "validated_zero_jobs"
			}
			return nil
		}
		if len(rows) < 10 {
			m["stop_reason"] = "short_page_before_reported_total"
			if len(rows) == 0 {
				m["stop_reason"] = "pagination_ended_before_reported_total"
			}
			return errConflict
		}
		if len(s.Jobs) >= maxJobs {
			m["stop_reason"] = "maximum_results_reached"
			return errLimit
		}
	}
}
