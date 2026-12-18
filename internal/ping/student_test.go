package ping

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type scoreCase struct {
	Job                       Job
	Profile, Origin, Location string
	Want                      Object
	Now                       time.Time
	Posting                   *string
	Recency                   bool
}

func assertObject(t *testing.T, name string, got, want Object) {
	t.Helper()
	keys := maps.Clone(want)
	if keys == nil {
		keys = Object{}
	}
	maps.Copy(keys, got)
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		a, ok := got[k]
		b, exists := want[k]
		if ok != exists || compact(a) != compact(b) {
			t.Errorf("%s %s: %.500s (%t), want %.500s (%t)", name, k, compact(a), ok, compact(b), exists)
		}
	}
}
func testProfiles(t *testing.T) map[string]*Profile {
	t.Helper()
	p, err := LoadProfile("../../config/candidate_profile.yaml")
	if err != nil {
		t.Fatal(err)
	}
	local := *p
	local.Geography.Relocate = false
	return map[string]*Profile{"configured": p, "local": &local}
}
func TestProfile(t *testing.T) {
	p := testProfiles(t)["configured"]
	var got Object
	if err := json.Unmarshal([]byte(compact(p)), &got); err != nil {
		t.Fatal(err)
	}
	assertObject(t, p.Name, got, examples[scoreCase](t, "profile")[0].Want)
	if !p.international() || testProfiles(t)["local"].international() {
		t.Error("relocation gate")
	}
	path := filepath.Join(t.TempDir(), "invalid.yaml")
	data, err := os.ReadFile("../../config/candidate_profile.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"year: 2027": "year: 1999", "preferred_start_month: 5": "preferred_start_month: 13", "domains: 0.55": "domains: 0.01", "role_relevance: 0.60": "role_relevance: 1.0", "canada: 1.00": "other: 1.00", "4: 1.00": "0: 1.00", "unknown_score: 0.55": "unknown_score: -1", "(?:AI|ML)": "(AI|ML", "company_names:": "bad_names:"} {
		changed := strings.Replace(string(data), k, v, 1)
		if err := os.WriteFile(path, []byte(changed), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadProfile(path); err == nil {
			t.Errorf("accepted %q", v)
		}
	}
}
func TestStudentGates(t *testing.T) {
	profiles := testProfiles(t)
	for _, c := range examples[struct{ Title, Location, Origin, Want string }](t, "location") {
		if got := (Job{Title: c.Title, Location: c.Location}).studentLocation(); got != c.Want {
			t.Errorf("%s %q: %s want %s", c.Origin, c.Location, got, c.Want)
		}
	}
	for i, c := range examples[struct {
		Job                   Job
		Origin, Profile, Want string
	}](t, "exclusion") {
		if got := c.Job.studentExclusion(profiles[c.Profile]); got != c.Want {
			t.Errorf("%d %s %q: %s want %s", i, c.Origin, c.Job.Title, got, c.Want)
		}
	}
}
func TestPreferences(t *testing.T) {
	profiles := testProfiles(t)
	for i, c := range examples[scoreCase](t, "preference") {
		assertObject(t, fmt.Sprint(i, " ", c.Origin), profiles[c.Profile].preferences(c.Job, c.Location), c.Want)
	}
}
