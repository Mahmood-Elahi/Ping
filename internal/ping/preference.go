package ping

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const technicalTitle = `\b(?:engineer(?:ing)?|developer|scientist|research|firmware|embedded|software|hardware|electrical|computer|robot(?:ics)?|autonom(?:y|ous)|perception|vision|controls?|systems?|architect(?:ure)?|compiler|inference|silicon|asic|fpga|verification|validation|data science|technical|compute|supercomputing|performance tools?)\b`

func (p *Profile) domainScore(j Job) (names, reasons []string, score, bonus float64) {
	names = []string{}
	label, detail := j.roleLabel(), j.Description+" "+strings.Join(j.Offices, " ")
	technical := matches(technicalTitle, label)
	var weights []float64
	for _, d := range p.Domains {
		match := func(pattern string) bool {
			compiled := profilePattern(pattern)
			return compiled.MatchString(label) || technical && compiled.MatchString(detail)
		}
		if slices.ContainsFunc(d.Patterns, match) {
			names = append(names, d.Name)
			weights = append(weights, d.Weight)
			reasons = append(reasons, "+ "+d.Label+" match")
		}
	}
	if len(weights) == 0 {
		return names, []string{"- No preferred technical-domain evidence"}, 0, 0
	}
	slices.Sort(weights)
	slices.Reverse(weights)
	var rest float64
	for _, w := range weights[1:] {
		rest += w
	}
	bonus = min(p.Cap, rest*p.Multi)
	return names, reasons, min(100, 80*weights[0]+bonus), bonus
}

const monthRE = `(january|february|march|april|may|june|july|august|september|october|november|december)`
const yearRE = `20\d{2}`

func (t targetTerm) score(text string) (string, float64, []string, string) {
	year := strconv.Itoa(t.Year)
	season := regexp.QuoteMeta(t.Season)
	month := time.Month(t.Month).String()
	label := titleCase(t.Season) + " " + year
	patterns := []string{season + termGap + year, year + termGap + season, month + termGap + year, year + termGap + month, fmt.Sprintf(`%s[-/]%02d(?:[-/]\d{1,2})?`, year, t.Month)}
	found := []string{}
	for _, pat := range patterns {
		if s := re(`(?i)\b` + pat + `\b`).FindString(text); s != "" && !slices.Contains(found, s) {
			found = append(found, s)
		}
	}
	if len(found) > 0 {
		return "preferred", t.Preferred, found, "+ " + label + " start"
	}
	explicit := re(`(?i)\b(?:` + seasonRE + termGap + yearRE + "|" + yearRE + termGap + seasonRE + "|" + monthRE + termGap + yearRE + `)\b`)
	for _, s := range explicit.FindAllString(text, -1) {
		if !slices.Contains(found, s) {
			found = append(found, s)
		}
	}
	if len(found) > 0 {
		return "mismatch", t.Mismatch, found, "- Outside " + label + " start term"
	}
	return "unknown", t.Unknown, found, "? Start term not stated"
}

func (j Job) months() int {
	var texts []string
	walkMetadata(j.Raw, func(_, key string, v any) {
		if strings.Contains(key, "duration") && str(v) != "" {
			texts = append(texts, str(v))
		}
	})
	texts = append(texts, j.Title, j.Description)
	for _, s := range texts {
		m := number(capture(`(?i)\b(\d{1,2})\s*[- ]?months?\b`, s))
		if m >= 1 && m <= 36 {
			return m
		}
	}
	pattern := re(`(?i)\b` + monthRE + `(?:\s+20\d{2})?\s*(?:-|–|—|to|through|until)\s*` + monthRE + `(?:\s+20\d{2})?\b`)
	for _, s := range texts {
		if match := pattern.FindStringSubmatch(s); len(match) > 0 {
			months := strings.Split(strings.Trim(monthRE, "()"), "|")
			return (slices.Index(months, fold(match[2]))-slices.Index(months, fold(match[1]))+12)%12 + 1
		}
	}
	return 0
}

func (p *Profile) durationScore(months int) (string, float64, string) {
	value, ok := p.Duration.Scores[months]
	switch {
	case months == 0:
		return "unknown", p.Duration.Unknown, "? Duration not stated"
	case !ok:
		return "other", p.Duration.Unlisted, fmt.Sprintf("~ %d-month duration (not explicitly configured)", months)
	case value >= 0.99:
		return "preferred", value, fmt.Sprintf("+ Preferred %d-month duration", months)
	case value >= 0.8:
		return "acceptable", value, ""
	default:
		return "conditional", value, fmt.Sprintf("- Conditional %d-month duration", months)
	}
}

func (j Job) geography(status string) (string, string) {
	switch status {
	case "eligible_canada", "eligible_remote_canada":
		return "canada", "+ Canada"
	case "eligible_us_onsite", "eligible_us_hybrid", "eligible_remote_us":
		return "united_states", "~ United States (relocation acceptable)"
	case "manual_review_missing", "eligible_north_america", "eligible_remote_north_america", "eligible_remote_unspecified", "eligible_worldwide":
		return "unknown", "? Geography not specific"
	}
	if j.Location == "" {
		return "unknown", "? Geography not specific"
	}
	return "international", "~ International (relocation acceptable)"
}

func (j Job) workArrangement(metadata string) string {
	text := j.Location + " " + metadata
	switch {
	case matches(`\bhybrid\b`, text):
		return "hybrid"
	case matches(`\bremote\b|\bvirtual\b|\bwork from home\b`, text):
		return "remote"
	case j.Location != "":
		return "onsite_or_unspecified"
	default:
		return "unknown"
	}
}

func boundedScore(f float64) int { return max(0, min(100, int(math.RoundToEven(f)))) }
func (p *Profile) preferences(j Job, location string) Object {
	metadata := scalarText(j.Raw, false)
	names, domains, domainScore, bonus := p.domainScore(j)
	term, termScore, evidence, termReason := p.Term.score(j.Title + " " + j.Description + " " + metadata)
	months := j.months()
	duration, durationScore, durationReason := p.durationScore(months)
	geo, geoReason := j.geography(location)
	reasons := append([]string{termReason}, domains...)
	if durationReason != "" {
		reasons = append(reasons, durationReason)
	}
	reasons = append(reasons, geoReason)
	w := p.Weights
	score := w["domains"]*(domainScore/100) + w["term"]*termScore + w["duration"]*durationScore + w["geography"]*p.Geography.Scores[geo]
	var monthValue any
	if months != 0 {
		monthValue = months
	}
	return Object{
		"score": boundedScore(score * 100), "term_match": term, "term_evidence": evidence,
		"duration_months": monthValue, "duration_match": duration, "geography_match": geo,
		"work_arrangement": j.workArrangement(metadata), "matched_domain_clusters": names,
		"domain_match_score": math.RoundToEven(domainScore*100) / 100,
		"multi_domain_bonus": math.RoundToEven(bonus*100) / 100, "reasons": reasons,
		"international_work_authorization_required": p.Geography.Auth && contains(geo, "united_states", "international"),
	}
}
func (p *Profile) blend(role int, preference Object) int {
	score := p.Role*float64(role) + p.Preference*float64(number(preference["score"]))
	if preference["term_match"] == "mismatch" {
		score -= float64(p.Term.Penalty)
	}
	return boundedScore(score)
}
