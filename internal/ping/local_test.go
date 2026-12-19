package ping

import (
	"path/filepath"
	"testing"
)

func TestLocalJobs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs", "jobsearch.db")
	ctx := t.Context()
	db, err := openJobs(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	check := func(row Object, want bool) {
		t.Helper()
		if added, err := db.save(ctx, row); err != nil || added != want {
			t.Fatal(added, err, row)
		}
	}
	j := ready().Jobs[0]
	j.Brands = []string{"Child"}
	check(j.localRow(testNow), true)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openJobs(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if exists, err := db.exists(ctx, j.URL); err != nil || !exists {
		t.Fatal(exists, err)
	}
	j.Title = "Changed"
	check(j.localRow(testNow), false)
	row := Object{"title": "Analyst", "company": "Other", "job_responsibilities": []any{"task", "task 2"}, "job_requirements": []string{"skill"}, "easy_apply": true}
	check(row, true)
	check(row, false)
	if _, err := db.save(ctx, Object{"title": "anonymous"}); err == nil {
		t.Fatal("accepted unowned job")
	}
	var info, apply, description string
	if err := db.QueryRow("select job_insights,apply_info from jobs where source_url=?", j.URL).Scan(&info, &apply); err != nil {
		t.Fatal(err)
	}
	var insights Object
	if !decode(info, &insights) || field(insights, "child_brands.0") != "Child" || field(insights, "company_careers_job_id") != j.ID || apply != compact(Object{"apply_url": j.URL}) {
		t.Fatal(info, apply)
	}
	if err := db.QueryRow("select job_description from jobs where easy_apply").Scan(&description); err != nil || description != "task\ntask 2\nRequirements:\nskill" {
		t.Fatal(err, description)
	}
	stats, err := db.stats(ctx)
	if err != nil || integer(stats["total_jobs"]) != 2 {
		t.Fatal(err, stats)
	}
}
