package ping

import (
	"fmt"
	"testing"
	"time"
)

func TestRanking(t *testing.T) {
	profiles := testProfiles(t)
	w := testReviewer(t)
	for i, c := range examples[struct {
		Jobs            []Job
		Now             time.Time
		Profile, Origin string
		Freshness       map[string]Object
		Retention       *Retention
		Window          *int
		Limit           int
		Want            []Object
	}](t, "ranking") {
		r := ranking{profiles[c.Profile], c.Now, c.Freshness, c.Retention, c.Window, c.Limit}
		got, err := r.rank(t.Context(), w, c.Jobs, true, "", nil)
		if err != nil || len(got) != len(c.Want) {
			t.Errorf("%d %s: %d rows want %d (%v)", i, c.Origin, len(got), len(c.Want), err)
			continue
		}
		for k, row := range got {
			assertObject(t, fmt.Sprint(i, "/", k, " ", c.Origin), row, c.Want[k])
		}
	}
	if _, err := (ranking{Freshness: map[string]Object{}}).rank(t.Context(), w, []Job{{ID: "x", Source: "example"}}, true, "", nil); err == nil {
		t.Error("ranked without required lifecycle annotation")
	}
}

func TestScores(t *testing.T) {
	w := testReviewer(t)
	profiles := testProfiles(t)
	for i, c := range examples[scoreCase](t, "score") {
		var age any
		if c.Recency {
			date := extractDate(c.Job.fields(), postedAt, c.Now).value
			if c.Posting != nil {
				date = *c.Posting
			}
			age = postingAge(date, c.Now)
		}
		data, err := w.evaluate(t.Context(), "score", Object{"student": true, "profile": profiles[c.Profile], "rows": []Object{{"job": profiles[c.Profile].reviewJob(c.Job, true), "sections": educationSections(c.Job), "age": age}}})
		if err != nil {
			t.Fatal(err)
		}
		score := obj(at(data, "rows.0"))
		score["band"] = score["relevance_band"]
		delete(score, "relevance_band")
		delete(score, "relevance_score")
		delete(score, "annotation")
		assertObject(t, fmt.Sprint(i, " ", c.Origin), score, c.Want)
	}
}

func TestPreferences(t *testing.T) {
	w := testReviewer(t)
	profiles := testProfiles(t)
	for i, c := range examples[scoreCase](t, "preference") {
		p := profiles[c.Profile]
		data, err := w.evaluate(t.Context(), "preferences", Object{"job": p.reviewJob(c.Job, true), "profile": p, "location": c.Location})
		if err != nil {
			t.Fatal(err)
		}
		assertObject(t, fmt.Sprint(i, " ", c.Origin), data, c.Want)
	}
}
