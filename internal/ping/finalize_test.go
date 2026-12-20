package ping

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
)

func examples[T any](t *testing.T, path string) []T {
	t.Helper()
	f, e := os.Open("../testdata/" + path + ".jsonl")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(nil, 8<<20)
	var out []T
	for s.Scan() {
		var v T
		if e = json.Unmarshal(s.Bytes(), &v); e != nil {
			t.Fatal(e)
		}
		out = append(out, v)
	}
	if s.Err() != nil || len(out) == 0 {
		t.Fatal(path, s.Err())
	}
	return out
}
func TestAuthority(t *testing.T) {
	for i, c := range examples[struct {
		Input    Evidence
		Counts   [4]int
		Health   string
		Complete bool
	}](t, "authority") {
		n := c.Counts
		code := c.Input.check(n[0], n[1], n[2], n[3])
		if code != c.Health || c.Complete != contains(code, healthy, degraded) {
			t.Errorf("%d: %s expected %s", i, code, c.Health)
		}
	}
}
func TestJobIdentity(t *testing.T) {
	for _, v := range examples[struct {
		Input         Job
		Key, Provider string
	}](t, "identity") {
		k, e := v.Input.Key()
		if e != nil || k != v.Key || v.Input.ProviderKey() != v.Provider {
			t.Fatal(v, k, e)
		}
	}
	for _, v := range examples[[2]string](t, "html") {
		if s := htmlText(v[0]); s != v[1] {
			t.Errorf("%q != %q", s, v[1])
		}
	}
}
func ready() Result {
	a := Target{Name: "Test", SourceScope: "default", SourceActivation: "active", InventoryAuthority: "authoritative", Platform: "greenhouse", Slug: "acme"}
	r := Result{Target: a, Jobs: []Job{a.job("greenhouse:acme", "1", "Developer", "Calgary", "https://example.org/1")}}
	r.verified()
	r.total(1)
	return r
}
func TestInventory(t *testing.T) {
	r := ready()
	r.Inventory = []InventoryItem{{"1", "greenhouse:acme"}, {"2", "greenhouse:acme"}}
	r.Total = ptr(2)
	r.Failures = []Failure{{ID: "2", Outcome: "unreadable"}}
	r.finalize(nil)
	if !r.Authoritative() || r.Health != degraded {
		t.Fatal(r)
	}
	r.NextPage = ptr(2)
	if r.Authoritative() {
		t.Fatal("late continuation")
	}
	for _, mutate := range []func(*Result){
		func(r *Result) { r.Jobs[0].Company = "Other" },
		func(r *Result) { r.Jobs[0].Scope = "elsewhere" },
		func(r *Result) { r.Inventory = []InventoryItem{{"2", "greenhouse:acme"}} },
		func(r *Result) { r.Jobs = append(r.Jobs, r.Jobs[0]) },
		func(r *Result) { r.Failures = []Failure{{ID: "missing", Outcome: "unreadable"}} },
		func(r *Result) { r.Target.InventoryAuthority = "discovery_only" },
		func(r *Result) { r.Target.SourceActivation = "partial" },
		func(r *Result) { r.Mode = "incremental_positive_only" },
		func(r *Result) { r.Limited = true },
	} {
		r := ready()
		mutate(&r)
		r.finalize(nil)
		if r.Authoritative() {
			t.Fatal(r)
		}
	}
}
func BenchmarkHTML(b *testing.B) {
	for b.Loop() {
		out := make([]string, 10000)
		for i := range out {
			out[i] = htmlText("<p>R&amp;D   Intern</p><br>Calgary")
		}
	}
}
func BenchmarkFinalize(b *testing.B) {
	for b.Loop() {
		out := make([]Result, 10000)
		for i := range out {
			e := Evidence{Identity: "validated", Declared: true, Total: ptr(20), Terminal: "authoritative_total", Stop: "reported_total_reached"}
			code := e.check(20, 20, 0, 0)
			out[i] = Result{Evidence: e, Health: code, Complete: code == healthy, InventoryComplete: code == healthy}
		}
	}
}
