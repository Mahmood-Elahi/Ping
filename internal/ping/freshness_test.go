package ping

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testTiming(t *testing.T) Timing {
	t.Helper()
	c, err := LoadTiming("../../config/freshness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return c
}
func TestTiming(t *testing.T) {
	c := testTiming(t)
	if c.Removal.Scans != 2 {
		t.Fatal("expected two complete absences")
	}
	path := filepath.Join(t.TempDir(), "timing.yaml")
	data, err := os.ReadFile("../../config/freshness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"new_hours: 24": "new_hours: 75", "closed: 0": "closed: 101", "normal_days: 10": "normal_days: 2", "drop_stale: true": "drop_stale: 1", "removed_job_retention_days: 0": "", "high_deadline_days: 7": "high_deadline_days: 2", "consecutive_complete_scans: 2": "consecutive_complete_scans: 1", "low_after_days: 21": "low_after_days: 21\n  unexpected: 1"} {
		if err := os.WriteFile(path, []byte(strings.Replace(string(data), k, v, 1)), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTiming(path); err == nil {
			t.Errorf("accepted replacement %q", v)
		}
	}
}
func TestDates(t *testing.T) {
	for _, c := range examples[struct {
		Date         any
		Now          time.Time
		Want, Origin string
	}](t, "dates") {
		if got := sourceDate(c.Date, c.Now); got != c.Want {
			t.Errorf("%s %v got %q want %q", c.Origin, c.Date, got, c.Want)
		}
	}
	for _, c := range examples[struct {
		Row    Object
		Want   *time.Time
		Origin string
	}](t, "trust") {
		var want time.Time
		if c.Want != nil {
			want = *c.Want
		}
		if got := trustedPosting(c.Row); !got.Equal(want) {
			t.Errorf("%s %v got %s want %s", c.Origin, c.Row, got, want)
		}
	}
	for _, c := range examples[struct {
		Row    Object
		Want   bool
		Origin string
	}](t, "unverified") {
		if got := unverifiedPosting(c.Row); got != c.Want {
			t.Errorf("%s %v got %t want %t", c.Origin, c.Row, got, c.Want)
		}
	}
	cfg := testTiming(t)
	for i, c := range examples[struct {
		Row, Want Object
		Now       time.Time
		Config    *Timing
		Origin    string
	}](t, "posting") {
		timing := cfg
		if c.Config != nil {
			timing = *c.Config
		}
		assertObject(t, fmt.Sprint(i, " ", c.Origin), timing.posting(c.Row, c.Now), c.Want)
	}
}
func TestRetention(t *testing.T) {
	for _, c := range examples[struct {
		Row    Object
		Want   *float64
		Now    time.Time
		Origin string
	}](t, "age") {
		got, ok := ageDays(c.Row, c.Now)
		if ok != (c.Want != nil) || ok && math.Abs(got-*c.Want) > 1e-10 {
			t.Errorf("%s %v got %v %t want %s", c.Origin, c.Row, got, ok, compact(c.Want))
		}
	}
	r := testTiming(t).Retention
	now := parseTime("2026-12-18T12:00:00Z")
	boundary := now.AddDate(0, 0, -r.MaxAge)
	m := Object{postedAt: timestamp(boundary), "freshness_band": "stale"}
	if !r.persist(m, now) || r.current(m, now, false) || !r.current(m, now, true) {
		t.Fatal("inclusive retention or stale filter")
	}
	m[postedAt] = timestamp(boundary.Add(-time.Microsecond))
	if r.persist(m, now) || r.current(m, now, true) || r.pruneReason(m, now) != "over_60_days" {
		t.Fatal("recent discovery overrode age")
	}
	m["lifecycle_status"], m["status"] = removed, "closed"
	if r.pruneReason(m, now) != "removed_closed" {
		t.Fatal("prune precedence")
	}
}
