package ping

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"
)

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

func postingAge(date string, now time.Time) any {
	t := parseTime(date)
	if t.IsZero() || t.After(now) {
		return nil
	}
	return int(elapsedHours(t, now) / 24)
}

// Keep provider fields and lifecycle state outside the score response.
var scoreFields = strings.Fields(`
 relevance_score relevance_band relevance_reasons relevance_penalties score
 matched_categories domain_priority positive_signals negative_signals title_signals
 matching_rule location_status seasons season_boost work_authorization
 education_eligibility education_evidence education_reason role_relevance_score
 role_relevance_band candidate_preference_score candidate_preference_reasons
 term_match term_evidence duration_months duration_match geography_match
 work_arrangement matched_domain_clusters domain_match_score multi_domain_bonus
 international_work_authorization_required ranking_score`)

// Scoring and comparison are independent of provider identity, retention,
// and the evidence needed to join a job to its exact lifecycle annotation.
func (r ranking) rank(ctx context.Context, w *Worker, jobs []Job, student bool, keywords string, locations []string) ([]Object, error) {
	args := Object{"student": student, "profile": r.Profile, "keywords": keywords, "locations": locations, "limit": r.Limit}
	rows := make([]Object, 0, len(jobs))
	keys := make([]Object, 0, len(jobs))
	seen := map[[4]string]bool{}
	_, err := w.batches(ctx, "score", args, len(jobs), func(i int) any {
		j := jobs[i]
		row := Object{"job": r.Profile.reviewJob(j, true)}
		if student {
			row["sections"] = educationSections(j)
			var date string
			if r.Freshness != nil {
				key, _ := j.Key()
				date = field(r.Freshness[key], postedAt)
			} else {
				date = extractDate(j.fields(), postedAt, r.Now).value
			}
			row["age"] = postingAge(date, r.Now)
		}
		return row
	}, func(i int, value any) error {
		j := jobs[i]
		score := obj(value)
		if student && score["excluded"] == true {
			return nil
		}
		if n := integer(score["relevance_score"]); n < 0 || n > 100 || !contains(field(score, "relevance_band"), "low", "possible", "good", "high") {
			return errProtocol
		}
		var annotation Object
		if student {
			id := j.rankIdentity()
			if seen[id] {
				return nil
			}
			seen[id] = true
			if r.Freshness != nil {
				key, err := j.Key()
				if err != nil {
					return err
				}
				annotation = r.Freshness[key]
				if annotation == nil {
					return fmt.Errorf("missing lifecycle annotation for %q", key)
				}
				if r.Retention != nil {
					if r.Now.IsZero() {
						return fmt.Errorf("retention filtering requires reference time")
					}
					recent := r.DiscoveryDays != nil && discovered(annotation, r.Now, *r.DiscoveryDays)
					if !r.Retention.current(annotation, r.Now, recent) {
						return nil
					}
				}
			}
			j.Raw = maps.Clone(j.Raw)
			if err := j.annotateEducation(obj(score["annotation"])); err != nil {
				return err
			}
			delete(score, "annotation")
		}
		item := j.fields()
		for k, v := range score {
			if !contains(k, scoreFields...) {
				return errProtocol
			}
			item[k] = v
		}
		maps.Copy(item, annotation)
		rows = append(rows, item)
		key := Object{"company": strings.TrimSpace(j.Company), "title": strings.TrimSpace(j.Title)}
		if student {
			key["company"], key["title"], key["job_id"] = fold(j.Company), fold(j.Title), strings.TrimSpace(j.ID)
		}
		for _, k := range []string{"ranking_score", "role_relevance_score", "candidate_preference_score", "domain_match_score", "relevance_score", "domain_priority", "season_boost"} {
			if v, ok := item[k]; ok {
				key[k] = v
			}
		}
		keys = append(keys, key)
		return nil
	})
	if err != nil {
		return nil, err
	}
	args["rows"] = keys
	data, err := w.evaluate(ctx, "order", args)
	if err != nil {
		return nil, err
	}
	indices := array(data["indices"])
	n := len(rows)
	if r.Limit > 0 {
		n = min(n, r.Limit)
	}
	return ordered(rows, indices, n)
}

func ordered[T any](rows []T, indices []any, n int) ([]T, error) {
	if indices == nil || len(indices) != n {
		return nil, errProtocol
	}
	seen := make([]bool, len(rows))
	out := make([]T, n)
	for i, v := range indices {
		index := integer(v)
		if index < 0 || index >= len(rows) || seen[index] {
			return nil, errProtocol
		}
		out[i], seen[index] = rows[index], true
	}
	return out, nil
}
