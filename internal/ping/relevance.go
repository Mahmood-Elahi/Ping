package ping

import (
	"cmp"
	"maps"
	"slices"
	"strings"
)

func nonNil[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

func (j Job) fields() Object {
	brands := unique(append(slices.Clone(j.Brands), labels(j.Raw["child_brands"], "")...)...)
	slices.SortFunc(brands, func(a, b string) int { return strings.Compare(fold(a), fold(b)) })
	if j.Raw == nil {
		j.Raw = Object{}
	}
	return Object{"job_id": j.ID, "company": j.Company, "title": j.Title, "location": j.Location, "url": j.URL, "updated_at": j.Updated, "source": j.Source, "departments": nonNil(j.Departments), "offices": nonNil(j.Offices), "description": null(j.Description), "raw_metadata": j.Raw, "source_scope": first(j.Scope, "default"), "cross_source_equivalence": j.Equivalence, "child_brands": brands}
}

func keywordPoints(title, query string) int {
	score := 0
	for _, phrase := range strings.FieldsFunc(query, func(r rune) bool { return r == ',' || r == ';' }) {
		phrase = strings.ToLower(strings.TrimSpace(phrase))
		if phrase == "" {
			continue
		}
		if strings.Contains(title, phrase) {
			return 18
		}
		all := true
		for _, word := range strings.Fields(phrase) {
			if strings.Contains(title, word) {
				score = max(score, 4)
			} else {
				all = false
			}
		}
		if all {
			score = max(score, 12)
		}
	}
	return score
}
func locationPointsFor(location string, locations []string) int {
	location = strings.ToLower(location)
	if location == "" {
		return 0
	}
	score := 0
	for _, s := range locations {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" {
			continue
		}
		if strings.Contains(s, location) || strings.Contains(location, s) {
			return 8
		}
		if strings.Contains(location, "remote") {
			score = 6
		}
	}
	return score
}

func band(score, high, good, possible int) string {
	switch {
	case score >= high:
		return "high"
	case score >= good:
		return "good"
	case score >= possible:
		return "possible"
	default:
		return "low"
	}
}
func (j Job) relevance(keywords string, locations []string) Object {
	reasons, positive := matchRules(j.roleLabel()+" "+strings.Join(j.Offices, " "), positiveRoles)
	penalties, negative := matchRules(j.Title, negativeRoles)
	score := positive + negative
	if v := keywordPoints(strings.ToLower(j.Title), keywords); v > 0 {
		score += v
		reasons = append(reasons, "keyword intent match")
	}
	if v := locationPointsFor(j.Location, locations); v > 0 {
		score += v
		reasons = append(reasons, "target location match")
	}
	if matches(hardExclusions, j.Title) || !matches(highSeniority, j.Title) {
		score = min(score, 64)
	}
	score = max(0, min(100, score))
	return Object{"score": score, "band": band(score, 80, 65, 55), "is_relevant": score >= 65, "reasons": unique(reasons...), "penalties": unique(penalties...)}
}

func rank(jobs []Job, keywords string, locations []string, limit int) []Object {
	out := make([]Object, 0, len(jobs))
	for _, j := range jobs {
		item := j.fields()
		relevant := j.relevance(keywords, locations)
		for _, key := range []string{"score", "band", "reasons", "penalties"} {
			item["relevance_"+key] = relevant[key]
		}
		out = append(out, item)
	}
	slices.SortStableFunc(out, func(a, b Object) int {
		return cmp.Or(
			cmp.Compare(integer(b["relevance_score"]), integer(a["relevance_score"])),
			strings.Compare(field(a, "company"), field(b, "company")), strings.Compare(field(a, "title"), field(b, "title")))
	})
	return boundedRows(out, limit)
}

func boundedRows(rows []Object, limit int) []Object {
	if limit > 0 && len(rows) > limit {
		return rows[:limit]
	}
	return rows
}

func (j Job) withEducation() (Job, Education) {
	j.Raw = maps.Clone(j.Raw)
	e := j.annotateEducation()
	return j, e
}
