package ping

import "testing"

func TestEducation(t *testing.T) {
	for i, c := range examples[struct {
		Job    Job
		Want   Education
		Origin string
	}](t, "education") {
		if got := c.Job.annotateEducation(); got != c.Want {
			t.Errorf("%d %s %s: %v want %v", i, c.Origin, c.Job.Title, got, c.Want)
		}
	}
}
