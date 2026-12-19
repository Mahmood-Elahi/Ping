package ping

import (
	"maps"
	"slices"
	"strings"
)

// The diagnostics artifact measures change from the legacy student matcher.
// It never changes filtering or ranking.
func (j Job) newlyAccepted(sig studentSignals, location string) string {
	restricted, _ := matchRules(j.Title, restrictedProgram[:4])
	if matches(`\b(?:senior|staff|principal|manager|director|lead|architect)\b`, j.Title) || len(restricted) > 0 ||
		!matches(`\b(?:intern|internship|co[ -]?op|student|university)\b`, j.Title) {
		return "student:" + sig.rule
	}
	loc := fold(j.Location)
	us := hasTerm(loc, usTerms) || matches(`\b(?:united states|u\.?s\.?a?)\b`, loc)
	canada := hasTerm(loc, canadaTerms)
	for _, v := range strings.FieldsFunc(loc, func(r rune) bool { return r == ',' || r == '/' || r == '|' }) {
		us = us || contains(strings.TrimSpace(v), stateCodes...)
		canada = canada || contains(strings.TrimSpace(v), provinceCodes...)
	}
	if loc == "" || matches(`\b(?:canada|canadian)\b`, j.Title+" "+loc) || matches(`\b(?:worldwide|global|anywhere)\b|north america`, loc) || !us && (canada || matches(`\bremote\b`, loc)) {
		return ""
	}
	return "location:" + location
}

func (r report) studentDiagnostics(profile *Profile, life *Reconciliation) Object {
	var accepted, before, total int
	excluded, added, locations, signals, seasons := map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}
	newRows, rejected, removedRows, ambiguous, reviews := []Object{}, []Object{}, []Object{}, []Object{}, []Object{}
	const limit = 10
	for _, result := range r.Results {
		for i, j := range result.Jobs {
			total++
			reason := ""
			if i < len(result.studentReasons) {
				reason = result.studentReasons[i]
			} else {
				// A failed or interrupted adapter may still have retained observations.
				j.Raw = maps.Clone(j.Raw)
				reason = j.studentExclusion(profile)
				if reason == "" && !profile.international() && j.studentLocation() == "excluded_other_location" {
					reason = "location"
				}
			}
			if contains(reason, "", "defense", "location", "graduate_only") {
				eligibility := field(j.Raw, "education_eligibility")
				evidence := field(j.Raw, "education_evidence")
				example := Object{"company": j.Company, "title": j.Title, "location": j.Location, "education_eligibility": eligibility, "education_evidence": evidence, "education_reason": field(j.Raw, "education_reason")}
				if eligibility == "graduate_only" {
					removedRows = append(removedRows, example)
				}
				if profile.international() || j.studentLocation() != "excluded_other_location" {
					before++
					if eligibility == "ambiguous" {
						ambiguous = append(ambiguous, example)
					}
					if len(reviews) < limit && (eligibility == "ambiguous" || eligibility == "undergraduate_allowed" && matches(`\b(?:graduate|master|ph\.?\s?d|doctoral|mba|j\.?d\.?|m\.?d\.?)\b`, evidence)) {
						reviews = append(reviews, example)
					}
				}
			}
			sample := func(rule string) Object {
				return Object{"company": j.Company, "title": j.Title, "location": j.Location, "rule": rule}
			}
			if reason != "" {
				excluded[reason]++
				if len(rejected) < limit {
					rejected = append(rejected, sample(reason))
				}
				continue
			}
			accepted++
			loc, sig := j.studentLocation(), j.studentSignals()
			locations[loc]++
			for _, s := range unique(slices.Concat(sig.strong, sig.contextual, sig.structured)...) {
				signals[s]++
			}
			found := j.seasons()
			if len(found) == 0 {
				found = []string{"unspecified"}
			}
			for _, v := range found {
				seasons[v]++
			}
			if rule := j.newlyAccepted(sig, loc); rule != "" {
				added[rule]++
				if len(newRows) < limit {
					newRows = append(newRows, sample(rule))
				}
			}
		}
	}
	out := Object{"total_normalized_jobs": total, "before_retained_jobs": before, "accepted_jobs": accepted, "after_retained_jobs": accepted,
		"exclusions_by_reason": excluded, "newly_accepted_jobs_by_matching_rule": added, "location_distribution": locations,
		"title_signal_distribution": signals, "season_distribution": seasons, "newly_accepted_examples": newRows, "still_rejected_examples": rejected,
		"graduate_only_roles_removed": removedRows, "ambiguous_roles_retained": ambiguous, "false_positive_review_samples": reviews}
	if life != nil {
		out["freshness"], out["date_parse_error_count"] = life.Summary, len(life.Failures)
		out["date_parse_failures"], out["date_diagnostic_counts"] = life.Failures, life.Diagnostics
	}
	return out
}
