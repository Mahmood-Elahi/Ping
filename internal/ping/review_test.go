package ping

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewFailureStopsScan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.mjs")
	const worker = `import {createInterface} from 'node:readline'
 for await (const line of createInterface({input:process.stdin})) {
   const {id}=JSON.parse(line)
   console.log(JSON.stringify({v:1,id,type:'result',ok:true,data:{rows:[]}}))
 }`
	if err := os.WriteFile(path, []byte(worker), 0600); err != nil {
		t.Fatal(err)
	}
	w := &Worker{Script: path, review: true}
	defer w.Close()
	calls := 0
	cfg := scanner{workers: 1, student: true, targets: []Target{fakeBoard("Acme")}, transport: singleBoard(&calls), review: w}
	r, err := cfg.run(t.Context())
	if !errors.Is(err, errProtocol) || calls != 1 || len(r.Results) != 0 || len(r.evidence().complete) != 0 {
		t.Fatal("lost filter decisions must block synchronization", calls, err)
	}
}

func TestReviewOrderValidation(t *testing.T) {
	for _, indices := range [][]any{nil, {0}, {0, 0}, {0, -1}, {0, 2}, {0, 0.5}, {0, "1"}} {
		if _, err := ordered([]string{"one", "two"}, indices, 2); !errors.Is(err, errProtocol) {
			t.Fatal(indices)
		}
	}
}

func TestReviewEvidence(t *testing.T) {
	w := testReviewer(t)
	p := testProfiles(t)["configured"]
	p.Domains = domains{{Name: "custom", Label: "Custom", Weight: 1, Patterns: []string{`\A(?i:firmware)\b`}}}
	j := Job{ID: "9007199254740993", Title: "Firmware Intern", Company: "Example", Location: "Canada", Raw: Object{"visa_id": json.Number("9007199254740993")}}
	rows, err := (ranking{Profile: p, Now: testNow}).rank(t.Context(), w, []Job{j}, true, "", nil)
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	if field(rows[0], "matched_domain_clusters.0") != "custom" || field(rows[0], "work_authorization.visa_id") != j.ID || field(rows[0], "job_id") != j.ID {
		t.Fatal(rows[0])
	}
}

func TestReviewMappedRoster(t *testing.T) {
	r := ready()
	r.finalize(nil)
	r.Jobs[0].Brands = []string{"Child"}
	report := report{Results: []Result{r}}
	before := compact(report.rolling(nil, testNow))
	b := brandMapping{Parent: r.Target.Name, Child: "Child", Source: "example", Field: "departments", Values: []string{"Child"}}
	if err := report.mapBrands(t.Context(), testReviewer(t), []brandMapping{b}); err != nil {
		t.Fatal(err)
	}
	p := report.publicationInput(nil)
	if len(p.Companies) != 2 || p.Companies[1]["company"] != "Child" || integer(p.Companies[1]["mapped_jobs"]) != 1 || len(p.Statuses) != 1 || compact(report.rolling(nil, testNow)) != before {
		t.Fatal(p)
	}
}
