package ping

import "testing"

func TestEducation(t *testing.T) {
	w := testReviewer(t)
	cases := examples[struct {
		Job    Job
		Want   Object
		Origin string
	}](t, "education")
	_, err := w.batches(t.Context(), "score", Object{"student": true}, len(cases), func(i int) any {
		j := cases[i].Job
		return Object{"job": j, "sections": educationSections(j)}
	}, func(i int, value any) error {
		assertObject(t, cases[i].Origin, obj(obj(value)["annotation"]), cases[i].Want)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStudentGates(t *testing.T) {
	w := testReviewer(t)
	profiles := testProfiles(t)
	for _, c := range examples[struct {
		Job                   Job
		Origin, Profile, Want string
	}](t, "exclusion") {
		data, err := w.evaluate(t.Context(), "filter", Object{"student": true, "profile": profiles[c.Profile], "rows": []Object{{"job": profiles[c.Profile].reviewJob(c.Job, false), "sections": educationSections(c.Job)}}})
		if err != nil {
			t.Fatal(err)
		}
		got := field(data, "rows.0.reason")
		// Location follows the job-type and education gates sampled here.
		if got == "location" {
			got = ""
		}
		if got != c.Want {
			t.Errorf("%s: %q want %q", c.Origin, got, c.Want)
		}
	}
}
