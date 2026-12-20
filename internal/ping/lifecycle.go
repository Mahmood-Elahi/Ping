package ping

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

type State struct {
	Version int               `json:"schema_version"`
	Updated any               `json:"updated_at"`
	Jobs    map[string]Object `json:"jobs"`
}

func emptyState() State { return State{Version: 1, Jobs: map[string]Object{}} }

type Reconciliation struct {
	State       State             `json:"state"`
	Current     map[string]Object `json:"annotations_by_key"`
	All         map[string]Object `json:"all_annotations_by_key"`
	Transitions []Object          `json:"transitions"`
	Summary     map[string]int    `json:"summary"`
	Failures    []Object          `json:"date_parse_failures"`
	Diagnostics map[string]int    `json:"date_diagnostic_counts"`
}

type absenceEvidence struct {
	complete  map[string]bool
	protected map[string]bool
}

func (s State) validate() error {
	if s.Version != 1 || s.Jobs == nil {
		return fmt.Errorf("invalid freshness state schema")
	}
	for key, row := range s.Jobs {
		if key == "" || row == nil {
			return fmt.Errorf("invalid lifecycle record %q", key)
		}
		if _, err := scopeKey(field(row, "company"), field(row, "source_scope")); err != nil {
			return fmt.Errorf("job %q: %w", key, err)
		}
		for _, k := range []string{"first_seen_at", "last_seen_at"} {
			if _, err := referenceTime(field(row, k)); err != nil {
				return fmt.Errorf("invalid %s for %q", k, key)
			}
		}
		if !contains(field(row, "lifecycle_status"), "", active, missing, removed) {
			return fmt.Errorf("invalid lifecycle status for %q", key)
		}
		if v := row["scope_ownership"]; v != nil && obj(v) == nil {
			return fmt.Errorf("malformed ownership for %q", key)
		}
		for logical, v := range obj(row["scope_ownership"]) {
			m := obj(v)
			expected, err := scopeKey(field(row, "company"), field(m, "source_scope"))
			if err != nil || expected != logical || field(m, "provider_source_key") == "" || !contains(field(m, "lifecycle_status"), "", active, missing, removed) {
				return fmt.Errorf("invalid scope ownership %q for %q", logical, key)
			}
		}
	}
	return nil
}

func describe(row Object, key string, m Object) {
	kind, _, _ := strings.Cut(key, ":")
	scope, _ := normalizeScope(field(m, "source_scope"))
	row["source_key"], row["identity_strength"] = key, kind
	row["company"], row["source_scope"] = field(m, "company"), scope
	row["source"], row["job_id"] = field(m, "source", "source_platform"), field(m, "job_id")
	row["url"], row["title"], row["location"] = field(m, "source_url", "apply_url", "url"), field(m, "title", "position"), field(m, "location")
}

func canonicalEntry(key string, m Object) Object {
	row := Object{}
	describe(row, key, m)
	for _, k := range []string{"first_seen_at", "last_seen_at", postedAt, "posting_date_basis", "removed_at", "reappeared_at", "scope_ownership"} {
		row[k] = m[k]
	}
	row["first_seen_basis"] = first(field(m, "first_seen_basis"), observed)
	row[closesAt] = null(field(m, closesAt, "source_deadline_at"))
	row["lifecycle_status"] = first(field(m, "lifecycle_status"), active)
	row["missing_scan_count"] = max(0, number(field(m, "missing_scan_count", "missing_successful_runs")))
	row["reappearance_count"] = max(0, number(m["reappearance_count"]))
	row["date_parse_errors"] = stringList(m["date_parse_errors"])
	return row
}

func repostDate(metadata, prior Object, now time.Time) string {
	if date := sourceDate(metadata["source_reposted_at"], now); date != "" && !parseTime(date).After(now) {
		return date
	}
	if prior["lifecycle_status"] == removed {
		date := sourceDate(metadata["source_last_published_at"], now)
		removedAt := parseTime(field(prior, "removed_at"))
		if d := parseTime(date); !removedAt.IsZero() && d.After(removedAt) && !d.After(now) {
			return date
		}
	}
	return ""
}

// A normal edit never moves a posting after first discovery. Permit a
// verified repost, a correction to weaker data or a more precise timestamp.
func updatePosting(row Object, posted dateEvidence, repost string, now time.Time) bool {
	basis := "absolute"
	if posted.status == "relative" {
		basis = "relative"
	}
	firstSeen := parseTime(field(row, "first_seen_at"))
	old := trustedPosting(row)
	previous := field(row, postedAt)
	if previous != "" && unverifiedPosting(row) {
		row["posting_date_basis"] = "unverified"
	}
	if t := parseTime(repost); t.After(firstSeen) && t.After(old) {
		row[postedAt], row["posting_date_basis"] = repost, "reposted"
		return true
	}
	t := parseTime(posted.value)
	if t.IsZero() || t.After(firstSeen) && posted.value != previous {
		return false
	}
	origin := row["posting_date_basis"]
	correction := origin == "relative" || origin == nil && !t.After(old) || origin != "reposted" && len(previous) == 10 && strings.HasPrefix(posted.value, previous+"T")
	if old.IsZero() || old.After(now) || basis == "absolute" && correction {
		row[postedAt], row["posting_date_basis"] = posted.value, basis
	}
	return false
}

func (r *Reconciliation) observe(key string, m, prior Object, now time.Time, basis string) (Object, string) {
	seen := timestamp(now)
	posted, deadline := extractDate(m, postedAt, now), extractDate(m, closesAt, now)
	var codes []string
	for kind, d := range map[string]dateEvidence{postedAt: posted, closesAt: deadline} {
		if contains(d.status, "missing", "malformed", "approximate") {
			r.Diagnostics[kind+"_"+d.status]++
		}
		for _, failure := range d.failures {
			failure["source_key"] = key
			r.Failures = append(r.Failures, failure)
			codes = append(codes, kind+":"+field(failure, "reason"))
		}
	}
	if deadline.value == "" {
		deadline.value = descriptionDeadline(field(m, "description"), now)
	}
	hours, dated := deadlineHours(deadline.value, now)
	closed := explicitlyClosed(m) || dated && hours < 0
	repost := repostDate(obj(m["raw_metadata"]), prior, now)
	row := canonicalEntry(key, prior)
	transition := "new"
	if prior == nil {
		row["first_seen_at"], row["first_seen_basis"] = seen, first(basis, observed)
		if repost != "" {
			row[postedAt], row["posting_date_basis"] = repost, "reposted"
		} else if posted.value != "" {
			row[postedAt], row["posting_date_basis"] = posted.value, "absolute"
			if posted.status == "relative" {
				row["posting_date_basis"] = "relative"
			}
		}
	} else {
		transition = "rediscovered"
		reposted := updatePosting(row, posted, repost, now)
		if !closed && contains(field(row, "lifecycle_status"), removed, missing) {
			row["reappeared_at"], row["reappearance_count"] = seen, integer(row["reappearance_count"])+1
			transition = "reappeared"
		}
		if reposted {
			transition = "reposted"
		}
	}
	describe(row, key, m)
	row["last_seen_at"], row["missing_scan_count"] = seen, 0
	if deadline.value != "" {
		row[closesAt] = deadline.value
	}
	row["lifecycle_status"] = active
	if closed {
		transition = "explicitly_closed"
		row["lifecycle_status"], row["removed_at"] = removed, first(field(row, "removed_at"), seen)
	}
	row["posting_date_corrected"] = prior != nil && row[postedAt] != nil && row[postedAt] != prior[postedAt]
	errors := unique(codes...)
	slices.Sort(errors)
	row["date_parse_errors"] = errors
	return row, transition
}

func (cfg Timing) reconcile(rows []Object, prior State, proof absenceEvidence, now time.Time, basis string) (Reconciliation, error) {
	r := Reconciliation{State: emptyState(), Current: map[string]Object{}, All: map[string]Object{}, Transitions: []Object{}, Failures: []Object{}, Diagnostics: map[string]int{"lifecycle_failures": 0}}
	if err := prior.validate(); err != nil {
		return r, err
	}
	if cfg.Removal.Scans < 2 || now.IsZero() {
		return r, fmt.Errorf("missing lifecycle policy or clock")
	}
	for _, kind := range []string{postedAt, closesAt} {
		for _, status := range []string{"missing", "malformed", "approximate"} {
			r.Diagnostics[kind+"_"+status] = 0
		}
	}
	r.State.Updated = timestamp(now)
	incoming, err := groupObservations(rows)
	if err != nil {
		return r, err
	}
	keys := slices.Sorted(maps.Keys(incoming))
	for _, key := range slices.Sorted(maps.Keys(prior.Jobs)) {
		if _, current := incoming[key]; !current {
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		group, current := incoming[key]
		old := prior.Jobs[key]
		var row Object
		transition := ""
		if current {
			row, transition = r.observe(key, group.first, old, now, basis)
		} else {
			row = canonicalEntry(key, old)
		}
		status := row["lifecycle_status"]
		updateOwnership(row, key, group, proof, timestamp(now), cfg.Removal.Scans)
		if !current && row["lifecycle_status"] != status {
			transition = missing
			if row["lifecycle_status"] == removed {
				transition = "removed_after_complete_absence"
			}
		}
		if transition != "" {
			tr := Object{"transition": transition}
			for _, k := range []string{"source_key", "company", "title", "lifecycle_status", "missing_scan_count"} {
				tr[k] = row[k]
			}
			r.Transitions = append(r.Transitions, tr)
		}
		r.State.Jobs[key] = row
		r.All[key] = cfg.annotation(row, now)
		if current {
			r.Current[key] = r.All[key]
		}
	}
	if err := r.State.validate(); err != nil {
		return Reconciliation{}, err
	}
	r.Summary = freshnessSummary(r.Current, r.All)
	slices.SortStableFunc(r.Failures, func(a, b Object) int {
		return cmp.Or(
			strings.Compare(field(a, "source_key"), field(b, "source_key")),
			strings.Compare(field(a, "field"), field(b, "field")),
			strings.Compare(field(a, "value"), field(b, "value")))
	})
	return r, nil
}
