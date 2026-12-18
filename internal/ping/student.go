package ping

import (
	"maps"
	"slices"
	"strings"
)

func hasTerm(text string, terms []string) bool {
	for _, term := range terms {
		if strings.Contains(text, term) {
			return true
		}
	}
	return false
}

func (j Job) studentLocation() string {
	loc, title := strings.ToLower(strings.TrimSpace(j.Location)), strings.ToLower(j.Title)
	if loc == "" {
		return "manual_review_missing"
	}
	remote := matches(`\bremote\b`, loc)
	if remote && matches(`\b(?:worldwide|global remote|remote globally|anywhere)\b`, loc) {
		return "eligible_worldwide"
	}
	province, state, foreign := false, false, false
	for _, v := range strings.FieldsFunc(loc, func(r rune) bool { return r == ',' || r == '/' || r == '|' }) {
		v = strings.TrimSpace(v)
		province = province || contains(v, provinceCodes...)
		state = state || contains(v, stateCodes...)
		foreign = foreign || contains(v, outsideCodes...)
	}
	explicitUS := matches(`(?:^|[^a-z])(?:united states|u\.?s\.?a?|us[- ]only)(?:[^a-z]|$)`, loc) || matches(`(?:^|[^a-z])(?:u\.?s\.?a?|united states)[- ]only(?:[^a-z]|$)`, title)
	namedUS := hasTerm(loc, usTerms)
	us := explicitUS || state || namedUS
	explicitCanada := province || matches(`\b(?:canada|canadian)\b`, title+" "+loc) || hasTerm(loc, provinceTerms)
	canada := explicitCanada || !us && hasTerm(loc, canadaTerms)
	outside := foreign || hasTerm(loc, outsideTerms)
	if outside && !explicitUS && !explicitCanada && !namedUS {
		return "excluded_other_location"
	}
	eligible := "eligible_"
	if remote {
		eligible += "remote_"
	}
	if !(canada && us) && strings.Contains(loc, "north america") {
		return eligible + "north_america"
	}
	if canada {
		return eligible + "canada"
	}
	if us {
		if remote {
			return "eligible_remote_us"
		}
		if matches(`\bhybrid\b`, loc) {
			return "eligible_us_hybrid"
		}
		return "eligible_us_onsite"
	}
	if !outside && remote {
		return "eligible_remote_unspecified"
	}
	return "excluded_other_location"
}

func matchRules(s string, rules []signalRule) ([]string, int) {
	names := []string{}
	points := 0
	for _, r := range rules {
		if matches(r.pattern, s) {
			names = append(names, r.name)
			points += r.points
		}
	}
	return names, points
}

func metadataValues(o Object, keys []string) []string {
	var values []string
	walkMetadata(o, func(_, key string, v any) {
		if !contains(key, keys...) {
			return
		}
		for _, x := range itemsOf(v) {
			if s := str(x); s != "" {
				values = append(values, s)
			}
		}
	})
	return values
}

type studentSignals struct {
	strong, contextual, structured []string
	rule, confidence               string
}

func (j Job) studentSignals() studentSignals {
	var sig studentSignals
	sig.strong, _ = matchRules(j.Title, strongTitle)
	sig.contextual, _ = matchRules(j.Title, contextTitle)
	corroborated := false
	for _, v := range metadataValues(j.Raw, jobTypeKeys) {
		list, _ := matchRules(v, strongTitle)
		sig.structured = append(sig.structured, list...)
		corroborated = corroborated || matches(`\bintern(?:ship)?s?\b|\bco\s*(?:[-/]\s*)?op\b|\bstudents?\b|\btemporary\b|\bseasonal\b|\bfixed\s*[- ]?term\b|\bplacement\b`, v)
	}
	switch {
	case len(sig.strong) > 0:
		sig.rule, sig.confidence = "strong_title:"+sig.strong[0], "explicit_title"
	case len(sig.structured) > 0:
		sig.rule, sig.confidence = "structured_job_type:"+sig.structured[0], "structured_metadata"
	case len(sig.contextual) > 0 && corroborated:
		sig.rule, sig.confidence = "contextual_title+structured_job_type", "contextual_title"
	case len(sig.contextual) > 0:
		for _, v := range metadataValues(j.Raw, programKeys) {
			strong, _ := matchRules(v, strongTitle)
			contextual, _ := matchRules(v, contextTitle)
			if len(strong)+len(contextual) > 0 {
				sig.rule, sig.confidence = "contextual_title+program_metadata", "contextual_title"
				break
			}
		}
	}
	return sig
}

func (j Job) restrictedSignals() []string {
	a, _ := matchRules(j.Title+" "+strings.Join(metadataValues(j.Raw, restrictedKeys), " "), restrictedProgram)
	b, _ := matchRules(j.Description, restrictedDescription)
	return unique(append(a, b...)...)
}

func (j *Job) studentExclusion(profile *Profile) string {
	senior := fold(re("(?i)" + studentSeniority).FindString(j.Title))
	if senior != "" && !(senior == "manager" && matches(`\b(?:product|program|technical\s+program)\s+managers?\b.*\bintern(?:ship)?s?\b`, j.Title)) {
		return "seniority"
	}
	if matches(newGrad, j.Title) {
		return "new_grad"
	}
	if len(j.restrictedSignals()) > 0 {
		return "eligibility"
	}
	if j.studentSignals().rule == "" {
		return "job_type"
	}
	if j.annotateEducation().Eligibility == "graduate_only" {
		return "graduate_only"
	}
	if profile != nil && profile.defenseWork(*j) {
		return "defense"
	}
	return ""
}

// Provider lists are already in source order. Keep it within each signal and
// location group. Only reorder when a bound would drop a potential match.
func prioritize(jobs []Job, limit int) []Job { return prioritizeBrands(jobs, limit, "") }
func prioritizeBrands(jobs []Job, limit int, attr string) []Job {
	if len(jobs) <= limit {
		return jobs
	}
	var groups [7][]Job
	for _, j := range jobs {
		sig := j.studentSignals()
		i := 6
		if sig.rule != "" {
			i = 0
			if sig.confidence == "contextual_title" {
				i = 3
			}
			switch j.studentLocation() {
			case "manual_review_missing":
				i++
			case "excluded_other_location":
				i += 2
			}
		}
		groups[i] = append(groups[i], j)
	}
	chosen := slices.Concat(groups[:6]...)
	remaining := groups[6]
	if attr != "" && len(chosen) < limit {
		covered := map[string]bool{}
		newBrand := func(j Job) bool {
			found := false
			for _, v := range itemsOf(at(j.Raw, attr)) {
				k := fold(str(v))
				if k != "" && !covered[k] {
					covered[k] = true
					found = true
				}
			}
			return found
		}
		for _, j := range chosen {
			newBrand(j)
		}
		backfill := remaining[:0]
		for _, j := range remaining {
			if newBrand(j) {
				chosen = append(chosen, j)
			} else {
				backfill = append(backfill, j)
			}
		}
		remaining = backfill
	}
	return append(chosen, remaining...)[:limit]
}

func (j Job) authorization() Object {
	out := Object{}
	walkMetadata(j.Raw, func(path, key string, v any) {
		if hasTerm(key, sponsorKeys) {
			out[path] = v
		}
	})
	return out
}

func scalarText(v any, forSeason bool) string {
	var parts []string
	var visit func(any)
	visit = func(v any) {
		switch x := v.(type) {
		case Object:
			for _, k := range slices.Sorted(maps.Keys(x)) {
				if forSeason && contains(normalizedKey(k), "description", "content", "qualifications", "responsibilities") {
					continue
				}
				visit(x[k])
			}
		case []any:
			for _, val := range x {
				visit(val)
			}
		default:
			if s := str(x); s != "" {
				parts = append(parts, s)
			}
		}
	}
	visit(v)
	return strings.Join(parts, " ")
}

const seasonRE = `(fall|autumn|winter|summer|spring)`
const termGap = `\s*[-/'’]?\s*`

func (j Job) seasons() []string {
	text := j.Title + " " + scalarText(j.Raw, true)
	names := map[string]string{"fall": "Fall", "autumn": "Fall", "winter": "Winter", "summer": "Summer", "spring": "Spring", "jan": "January", "january": "January", "01": "January", "may": "May", "05": "May", "sep": "September", "sept": "September", "september": "September", "09": "September"}
	var out []string
	for _, pattern := range []string{seasonRE, `(january|jan|may|september|sept|sep)`} {
		for _, m := range re(`(?i)\b`+pattern+termGap+`(20\d{2})\b`).FindAllStringSubmatch(text, -1) {
			out = append(out, names[fold(m[1])]+" "+m[2])
		}
	}
	for _, m := range re(`\b(20\d{2})[-/](01|05|09)(?:[-/]\d{1,2})?\b`).FindAllStringSubmatch(text, -1) {
		out = append(out, names[m[2]]+" "+m[1])
	}
	for _, m := range re(`(?i)\b(20\d{2})\s*[-/]?\s*intern(?:ship)?s?\b`).FindAllStringSubmatch(text, -1) {
		out = append(out, m[1]+" internship")
	}
	return unique(out...)
}
