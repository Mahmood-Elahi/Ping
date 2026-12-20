package ping

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestStagingGolden(t *testing.T) {
	for _, c := range examples[struct {
		At               time.Time
		Job, Want, Stage Object
		Origin           string
	}](t, "tracked") {
		got, err := trackedPayload(c.Job, c.At)
		if err != nil {
			t.Error(c.Origin, err)
			continue
		}
		assertJSON(t, c.Origin, got, c.Want)
		if c.Stage != nil {
			assertJSON(t, c.Origin, stageRow(got), c.Stage)
		}
	}
	// Keep the captured decimal lexemes when verifying exact wire sizes.
	f, err := os.Open("../testdata/chunks.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	total := 0
	for s.Scan() {
		var c struct {
			Rows              []Object
			MaxRows, MaxBytes int
			Origin            string
			Want              []struct {
				Rows, Size int
				Hash       string
			}
		}
		if !decode(s.Text(), &c) {
			t.Fatal("invalid chunk fixture")
		}
		parts, err := chunks(c.Rows, c.MaxRows, c.MaxBytes)
		if err != nil || len(parts) != len(c.Want) {
			t.Fatal(c.Origin, err)
		}
		for i, p := range parts {
			want := c.Want[i]
			if len(p.rows) != want.Rows || p.bytes != want.Size || p.bytes != len(compact(p.rows)) || want.Hash != "" && digest(compact(p.rows)) != want.Hash {
				t.Errorf("%s size %d expected %d hash %s want %s", c.Origin, p.bytes, want.Size, digest(compact(p.rows)), want.Hash)
			}
			if want.Hash != "" {
				total++
			}
		}
	}
	if total == 0 || s.Err() != nil {
		t.Fatal("missing hash examples", s.Err())
	}
	if _, err := chunks([]Object{{"job": "a"}}, 1, 3); err == nil {
		t.Error("oversized row accepted")
	}
	if compact(decimal(0)) != compact(json.Number("0.0")) {
		t.Error("lost persisted decimal")
	}
}
