package ping

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

func studentBand(score int) string { return band(score, 57, 55, 54) }
func seniorSignals(title string) []string {
	var found []string
	for _, v := range []string{"senior", "staff", "principal", "director", "head", "vice president", "executive"} {
		if matches(`\b`+v+`\b`, title) {
			found = append(found, v)
		}
	}
	if matches(`(?:^|[^A-Za-z])(?:vp|v\.p\.)(?:[^A-Za-z]|$)`, title) {
		found = append(found, "vp")
	}
	return found
}
func recencyBonus(date string, now time.Time) (string, int) {
	t := parseTime(date)
	if t.IsZero() || t.After(now) {
		return "", 0
	}
	days := int(elapsedHours(t, now) / 24)
	for _, b := range []struct{ days, points int }{{14, 8}, {30, 5}, {90, 2}} {
		if days <= b.days {
			return fmt.Sprintf("recent_source_date_within_%d_days", b.days), b.points
		}
	}
	return "", 0
}

func (j Job) scoreStudent(education Education, profile *Profile, now time.Time, recency bool, posted *string) Object {
	signal := j.studentSignals()
	score := rolePoints[signal.confidence]
	titleSignals := unique(slices.Concat(signal.strong, signal.contextual)...)
	positive := slices.Concat(titleSignals, signal.structured)
	if signal.confidence != "" {
		positive = append(positive, "student_role:"+signal.confidence)
	}
	var negative []string
	categories, priority := matchRules(j.Title, studentCategories)
	score += min(priority, 34)
	if len(categories) == 0 {
		score -= 5
		negative = append(negative, "no_target_domain_match")
	}
	if re(partnerTitle).MatchString(j.Title) {
		score -= 3
		negative = append(negative, "university_partner_program")
	}
	location := j.studentLocation()
	if profile == nil {
		if n := locationPoints[location]; n > 0 {
			score += n
			positive = append(positive, location)
		} else if strings.HasPrefix(location, "excluded_") {
			score -= 25
			negative = append(negative, "outside_canada_us_scope")
		}
	}
	switch education.Eligibility {
	case "undergraduate_allowed":
		score += 4
		positive = append(positive, "education:undergraduate_allowed")
	case "ambiguous":
		score -= 2
		negative = append(negative, "education:ambiguous")
	}
	if senior := seniorSignals(j.Title); len(senior) > 0 {
		score -= 50
		negative = append(negative, senior...)
	}
	if restrictions := j.restrictedSignals(); len(restrictions) > 0 {
		score -= 60
		negative = append(negative, restrictions...)
	}
	if matches(newGrad, j.Title) {
		score -= 55
		negative = append(negative, "new_grad")
	}
	seasons, boost := j.seasons(), 0
	if profile == nil && len(seasons) > 0 {
		boost = 3
		for _, season := range seasons {
			if contains(season, targetSeasons...) {
				boost = 8
				positive = append(positive, "target_season:"+season)
			}
		}
		score += boost
	}
	if recency {
		date := ""
		if posted != nil {
			date = *posted
		} else {
			date = extractDate(j.fields(), postedAt, now).value
		}
		if reason, n := recencyBonus(date, now); n > 0 {
			score += n
			positive = append(positive, reason)
		}
	}
	score = max(0, min(score, 100))
	out := Object{
		"score": score, "band": studentBand(score), "matched_categories": categories, "domain_priority": priority,
		"positive_signals": unique(positive...), "negative_signals": unique(negative...), "title_signals": titleSignals, "matching_rule": null(signal.rule),
		"location_status": location, "seasons": seasons, "season_boost": boost, "work_authorization": j.authorization(),
		"education_eligibility": education.Eligibility, "education_evidence": education.Evidence, "education_reason": education.Reason,
	}
	if profile != nil {
		pref := profile.preferences(j, location)
		combined := profile.blend(score, pref)
		out["role_relevance_score"], out["role_relevance_band"] = score, studentBand(score)
		out["candidate_preference_score"], out["candidate_preference_reasons"] = pref["score"], pref["reasons"]
		delete(pref, "score")
		delete(pref, "reasons")
		maps.Copy(out, pref)
		out["score"], out["ranking_score"], out["band"] = combined, combined, studentBand(combined)
	}
	return out
}

type ranking struct {
	Profile       *Profile
	Now           time.Time
	Freshness     map[string]Object
	Retention     *Retention
	DiscoveryDays *int
	Limit         int
}

func (j Job) rankIdentity() [4]string {
	if j.ID != "" {
		return [4]string{"id", fold(j.Company), fold(j.Source), strings.TrimSpace(j.ID)}
	}
	if j.URL != "" {
		return [4]string{"url", strings.TrimSpace(j.URL)}
	}
	return [4]string{"fallback", fold(j.Company), fold(j.Title), fold(j.Location)}
}

func (r ranking) students(jobs []Job) ([]Object, error) {
	out := make([]Object, 0, len(jobs))
	seen := map[[4]string]bool{}
	for _, j := range jobs {
		if r.Profile != nil && r.Profile.defenseWork(j) {
			continue
		}
		id := j.rankIdentity()
		if seen[id] {
			continue
		}
		seen[id] = true
		var annotation Object
		var posted *string
		if r.Freshness != nil {
			key, err := j.Key()
			if err != nil {
				return nil, err
			}
			annotation = r.Freshness[key]
			if annotation == nil {
				return nil, fmt.Errorf("missing lifecycle annotation for %q", key)
			}
			if r.Retention != nil {
				if r.Now.IsZero() {
					return nil, fmt.Errorf("retention filtering requires reference time")
				}
				recent := r.DiscoveryDays != nil && discovered(annotation, r.Now, *r.DiscoveryDays)
				if !r.Retention.current(annotation, r.Now, recent) {
					continue
				}
			}
			value := field(annotation, postedAt)
			posted = &value
		}
		job, education := j.withEducation()
		item := job.fields()
		score := job.scoreStudent(education, r.Profile, r.Now, posted == nil || *posted != "", posted)
		item["relevance_score"], item["relevance_band"] = score["score"], score["band"]
		delete(score, "band")
		maps.Copy(item, score)
		maps.Copy(item, annotation)
		out = append(out, item)
	}
	order := []string{"relevance_score", "domain_priority", "season_boost"}
	if r.Profile != nil {
		order = []string{"ranking_score", "role_relevance_score", "candidate_preference_score", "domain_match_score"}
	}
	slices.SortStableFunc(out, func(a, b Object) int {
		for _, key := range order {
			if key == "domain_match_score" {
				if n := cmp.Compare(b[key].(float64), a[key].(float64)); n != 0 {
					return n
				}
			} else if n := cmp.Compare(integer(b[key]), integer(a[key])); n != 0 {
				return n
			}
		}
		return cmp.Or(strings.Compare(fold(field(a, "company")), fold(field(b, "company"))), strings.Compare(fold(field(a, "title")), fold(field(b, "title"))), strings.Compare(field(a, "job_id"), field(b, "job_id")))
	})
	return boundedRows(out, r.Limit), nil
}
