package ping

import (
	"fmt"
	"testing"
	"time"
)

func TestScores(t *testing.T) {
	profiles := testProfiles(t)
	for i, c := range examples[scoreCase](t, "score") {
		j, e := c.Job.withEducation()
		assertObject(t, fmt.Sprint(i, " ", c.Origin), j.scoreStudent(e, profiles[c.Profile], c.Now, c.Recency, c.Posting), c.Want)
	}
	for i, c := range examples[scoreCase](t, "ordinary") {
		assertObject(t, fmt.Sprint(i, " ", c.Origin), c.Job.relevance("software engineer, systems; staff", []string{"Calgary", "Canada"}), c.Want)
	}
}

func TestRanking(t *testing.T) {
	profiles := testProfiles(t)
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
		got, err := r.students(c.Jobs)
		if err != nil || len(got) != len(c.Want) {
			t.Errorf("%d %s: %d rows want %d (%v)", i, c.Origin, len(got), len(c.Want), err)
			continue
		}
		for k, row := range got {
			assertObject(t, fmt.Sprint(i, "/", k, " ", c.Origin), row, c.Want[k])
		}
	}
	if _, err := (ranking{Freshness: map[string]Object{}}).students([]Job{{ID: "x", Source: "example"}}); err == nil {
		t.Error("ranked without required lifecycle annotation")
	}
}
