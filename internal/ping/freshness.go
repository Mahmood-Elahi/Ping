package ping

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	active   = "active"
	missing  = "possibly_missing"
	removed  = "removed"
	observed = "observed_at_scan"
)

func stringList(v any) []string {
	switch x := v.(type) {
	case []string:
		return slices.Clone(x)
	case []any:
		out := make([]string, 0, len(x))
		for _, v := range x {
			if s := str(v); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if s := strings.TrimSpace(x); s != "" {
			return []string{s}
		}
	}
	return []string{}
}

// Formatting first preserves decimal ties for the exact binary input.
func rounded(v float64, places int) float64 {
	n, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'f', places, 64), 64)
	return n
}
func reasonNumber(n float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(max(0, n), 'f', 1, 64), ".0")
}

func (c Timing) freshness(hours float64) string {
	f := c.Freshness
	for i, limit := range []int{f.New, f.Fresh * 24, f.Normal * 24, f.Aging * 24} {
		if hours <= float64(limit) {
			return freshnessBands[i]
		}
	}
	return "stale"
}
func (c Timing) posting(m Object, now time.Time) Object {
	t := trustedPosting(m)
	if t.IsZero() || t.After(now) {
		return Object{postedAt: nil, "freshness_age_source": nil, "age_days": nil, "freshness_band": nil,
			"freshness_reasons": []string{"posting_date_unknown"}, "posting_date_unverified": m[postedAt] != nil}
	}
	hours := elapsedHours(t, now)
	band := c.freshness(hours)
	return Object{postedAt: m[postedAt], "freshness_age_source": postedAt, "age_days": rounded(hours/24, 3), "freshness_band": band,
		"freshness_reasons": []string{"posted_" + reasonNumber(hours/24) + "_days_ago", "freshness_band_" + band}}
}

func (c Timing) urgency(status string, posting Object, discovery, deadline float64) (string, string) {
	u := c.Urgency
	if deadline < 0 {
		return "closed", "deadline_passed"
	}
	if status == removed {
		return "closed", "confirmed_removed"
	}
	if deadline <= float64(u.High*24) {
		band := "high"
		if deadline <= float64(u.Apply*24) {
			band = "apply_now"
		}
		return band, "deadline_in_" + reasonNumber(deadline/24) + "_days"
	}
	age, known := posting["age_days"].(float64)
	if known && (contains(field(posting, "freshness_band"), "aging", "stale") || age > float64(u.Low)) {
		return "low", "posting_age_" + reasonNumber(age) + "_days"
	}
	if discovery <= float64(u.New) {
		return "high", "first_seen_" + reasonNumber(discovery) + "_hours_ago"
	}
	if known && posting["freshness_band"] == "new" {
		return "high", "posted_" + reasonNumber(age) + "_days_ago"
	}
	return "normal", "no_strong_urgency_signal"
}

func (c Timing) annotation(m Object, now time.Time) Object {
	out := c.posting(m, now)
	for _, k := range []string{"source_key", "first_seen_at", "last_seen_at", "first_seen_basis", "posting_date_basis", closesAt, "removed_at"} {
		out[k] = m[k]
	}
	out["posting_date_corrected"] = m["posting_date_corrected"] == true
	status := first(field(m, "lifecycle_status"), active)
	out["lifecycle_status"], out["is_active"], out["status"] = status, status != removed, "active"
	if status == removed {
		out["status"] = "closed"
	}
	out["missing_scan_count"] = max(0, number(m["missing_scan_count"]))
	discovery, deadline := math.Inf(1), math.Inf(1)
	out["first_seen_age_hours"], out["deadline_days_remaining"] = nil, nil
	if t := parseTime(sourceDate(m["first_seen_at"], now)); !t.IsZero() {
		hours := elapsedHours(t, now)
		out["first_seen_age_hours"] = rounded(hours, 3)
		if hours >= 0 && contains(field(m, "first_seen_basis"), "", observed) {
			discovery = hours
		}
	}
	if h, ok := deadlineHours(m[closesAt], now); ok {
		deadline = h
		out["deadline_days_remaining"] = rounded(h/24, 3)
	}
	band, reason := c.urgency(status, out, discovery, deadline)
	out["urgency_band"], out["urgency_score"], out["urgency_reasons"] = band, c.Urgency.Scores[band], []string{reason}
	errors := stringList(m["date_parse_errors"])
	if out["posting_date_unverified"] == true {
		errors = append(errors, postedAt+":unparseable")
	}
	slices.Sort(errors)
	out["date_parse_errors"] = slices.Compact(errors)
	return out
}

func freshnessSummary(current, all map[string]Object) map[string]int {
	out := map[string]int{"total_jobs": len(all), "current_jobs": len(current), "posting_date_unknown": 0, missing: 0, removed: 0}
	for _, band := range freshnessBands {
		out[band] = 0
	}
	for _, band := range urgencyBands {
		out["urgency_"+band] = 0
	}
	for _, m := range current {
		out[first(field(m, "freshness_band"), "posting_date_unknown")]++
		out["urgency_"+field(m, "urgency_band")]++
	}
	for _, m := range all {
		if state := field(m, "lifecycle_status"); contains(state, missing, removed) {
			out[state]++
		}
	}
	return out
}
