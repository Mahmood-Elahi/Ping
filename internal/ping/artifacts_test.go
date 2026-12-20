package ping

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStudentDiagnostics(t *testing.T) {
	r := ready()
	r.Jobs = nil
	r.Exclusions = map[string]int{}
	// Legacy scope, education and profile examples from the tagged suites.
	for i, p := range [][2]string{{"Software Intern", "Seattle, WA"}, {"Product Manager Intern", "Canada"}, {"Summer Analyst", "Remote"}, {"Senior Software Intern", "Canada"}, {"Software Engineer", "Canada"}, {"Software Intern", "London, UK"}} {
		r.Jobs = append(r.Jobs, r.Target.job("greenhouse:acme", fmt.Sprint(i+1), p[0], p[1], fmt.Sprintf("https://example.org/%d", i+1)))
	}
	r.Total = ptr(len(r.Jobs))
	r.finalize(nil)
	w := testReviewer(t)
	sc := scanner{review: w, student: true, maxMatches: 1}
	if err := sc.filter(t.Context(), &r); err != nil {
		t.Fatal(err)
	}
	d := diagnosticSummary(t, w, r)
	if integer(d["total_normalized_jobs"]) != 6 || integer(d["before_retained_jobs"]) != 3 || integer(d["after_retained_jobs"]) != 3 || compact(d["exclusions_by_reason"]) != `{"job_type":1,"location":1,"seniority":1}` || len(d["newly_accepted_examples"].([]any)) != 3 || len(r.Matches) != 1 || r.Exclusions["limit"] != 2 {
		t.Fatal(d, r.Exclusions)
	}
	r.Jobs = nil
	sc.maxMatches = 0
	for _, desc := range []string{"Master's students only.", "Master's preferred.", "Bachelor's, Master's, or PhD candidates are accepted."} {
		r.Jobs = append(r.Jobs, Job{Title: "Software Intern", Location: "Canada", Description: desc})
	}
	if err := sc.filter(t.Context(), &r); err != nil {
		t.Fatal(err)
	}
	d = diagnosticSummary(t, w, r)
	if integer(d["before_retained_jobs"]) != 3 || integer(d["after_retained_jobs"]) != 2 || len(d["false_positive_review_samples"].([]any)) != 2 ||
		d["graduate_only_roles_removed"].([]any)[0].(Object)["education_reason"] != "graduate_students_only" || d["ambiguous_roles_retained"].([]any)[0].(Object)["education_reason"] != "graduate_preference_only" {
		t.Fatal(d)
	}
	var err error
	sc.profile, err = LoadProfile("../../config/candidate_profile.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r.Jobs = []Job{{Title: "Software Intern", Company: "Lockheed Martin", Location: "Canada"}, {Title: "Software Intern", Company: "Other", Location: "Munich, Germany"}}
	if err := sc.filter(t.Context(), &r); err != nil {
		t.Fatal(err)
	}
	d = diagnosticSummary(t, w, r)
	if integer(d["after_retained_jobs"]) != 1 || compact(d["exclusions_by_reason"]) != `{"defense":1}` {
		t.Fatal(d)
	}
}

func TestCoverageArtifacts(t *testing.T) {
	r := ready()
	r.Jobs[0].Title = "Principal Engineer"
	r.finalize(nil)
	r.Matches = r.Jobs
	rep := report{Results: []Result{{Target: Target{Name: "Manual|Check"}, Status: "manual_review_required", State: "failed"}, r}, Original: Object{}}
	w := testReviewer(t)
	files := artifactNames(t.TempDir(), testNow)
	ranked, err := (ranking{}).rank(t.Context(), w, r.Jobs, false, "Engineer", nil)
	if err != nil {
		t.Fatal(err)
	}
	err = files.write(t.Context(), w, rep, ranked, Object{}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if filepath.Base(files.jobs) != "job_postings_20261218_120000.json" || !strings.Contains(read(files.jobs), "Principal Engineer") ||
		!strings.Contains(read(files.markdown), `Manual\|Check`) || !strings.Contains(read(files.failures), `"failure_count": 1`) || !strings.Contains(read(files.coverage), `"configured_sources": 2`) ||
		!strings.Contains(read(files.ranked), "relevance_score") {
		t.Fatal("incompatible artifacts")
	}
	for _, path := range []string{files.coverageCSV, files.rankedCSV} {
		rows, err := csv.NewReader(strings.NewReader(read(path))).ReadAll()
		if err != nil || len(rows) < 2 || rows[0][0] != "company" || rows[1][0] != "Test" {
			t.Fatal(err, rows)
		}
		if path == files.coverageCSV && (rows[1][15] != "1" || rows[1][10] != "True" || rows[2][1] != "manual_review_required") {
			t.Fatal(rows)
		}
	}
}
func diagnosticSummary(t *testing.T, w *Worker, r Result) Object {
	d, err := w.studentDiagnostics(t.Context(), report{Results: []Result{r}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
