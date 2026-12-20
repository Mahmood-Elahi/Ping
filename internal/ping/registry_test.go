package ping

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestRegistry(t *testing.T) {
	a, e := Registry("../../config", false, false)
	if e != nil {
		t.Fatal(e)
	}
	b, e := Registry("../../config", true, true)
	if e != nil {
		t.Fatal(e)
	}
	f, e := os.Open("../testdata/registry.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	i := 0
	n := 0
	for s.Scan() {
		var expected [5]string
		if e = json.Unmarshal(s.Bytes(), &expected); e != nil {
			t.Fatal(e)
		}
		actual := [5]string{a[i].ScopeKey(), a[i].HealthKey(), digest(compact(a[i].values())), b[i].HealthKey(), digest(compact(b[i].values()))}
		if expected != actual {
			n++
			if n <= 5 {
				t.Errorf("%s: %v != %v", a[i].Name, expected, actual)
			}
		}
		i++
	}
	if n > 0 {
		t.Errorf("%d mismatches", n)
	}
	if s.Err() != nil || i != len(a) || i != len(b) {
		t.Fatal("registry length mismatch", i, len(a), len(b), s.Err())
	}
}
func TestScope(t *testing.T) {
	for _, s := range []string{"us:a", "north_america", "default", "x"} {
		if !scopePattern.MatchString(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"_a", "x:", "UK", "a:b:c", "us-2", "a_"} {
		if scopePattern.MatchString(s) {
			t.Fatal(s)
		}
	}
	a := Target{Name: " EXAMPLE ", Platform: "workday", Tenant: "employer", SourceScope: "default"}
	b := a
	b.MaxPages++
	if a.HealthKey() != b.HealthKey() {
		t.Fatal("tuning changed key")
	}
	b.SourceScope = "us"
	if b.HealthKey() == a.HealthKey() || !strings.Contains(b.HealthKey(), ":us:") {
		t.Fatal("scope collision")
	}
}
func BenchmarkRegistry(b *testing.B) {
	for b.Loop() {
		ts, err := Registry("../../config", true, true)
		if err != nil {
			b.Fatal(err)
		}
		for _, t := range ts {
			_ = t.HealthKey()
		}
	}
}
