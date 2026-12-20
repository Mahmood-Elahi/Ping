package ping

import (
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"
)

type memoryJournal struct {
	header      Object
	rows        []Object
	interrupted bool
}

func (db *memoryJournal) handle(r *http.Request, m Object) (int, any) {
	q := r.URL.Query()
	if strings.HasSuffix(r.URL.Path, chunkTable) {
		if r.Method == "POST" {
			if db.interrupted {
				return 500, Object{}
			}
			db.rows = append(db.rows, m)
			return 201, []Object{m}
		}
		return 200, db.rows
	}
	switch r.Method {
	case "GET":
		if db.header == nil || q.Get("status") == "neq.complete" && db.header["status"] == "complete" {
			return 200, []Object{}
		}
	case "POST":
		db.header = m
		db.header["status"] = "uploading"
		db.header["created_at"] = iso(testNow)
	case "PATCH":
		eq := func(k string) bool { return q.Get(k) == "eq."+field(db.header, k) }
		if !eq("scan_id") || !eq("status") {
			return 200, []Object{}
		}
		if q.Get("or") != "" {
			if db.header["lease_until"] != nil && !parseTime(field(db.header, "lease_until")).Before(parseTime(strings.TrimSuffix(strings.Split(q.Get("or"), "lt.")[1], ")"))) {
				return 200, []Object{}
			}
		} else if !eq("writer_token") {
			return 200, []Object{}
		}
		maps.Copy(db.header, m)
	}
	return 200, []Object{db.header}
}
func freezeSample(t *testing.T, db *memoryJournal) (journal, snapshot) {
	t.Helper()
	s := mockStore(t, db.handle)
	j := journal{s, uuid4()}
	p := samplePlan(t, s)
	return j, snapshot{1, 1, Object{"revision": "sample"}, p, publication{[]Object{}, []Object{}, map[string]string{}, Object{}}}
}
func TestJournalLease(t *testing.T) {
	db := &memoryJournal{}
	j, s := freezeSample(t, db)
	ctx := t.Context()
	if err := j.idle(ctx); err != nil {
		t.Fatal(err)
	}
	if err := j.freeze(ctx, s, "1234"); err != nil {
		t.Fatal(err)
	}
	if j.idle(ctx) == nil {
		t.Fatal("pending journal ignored")
	}
	id := s.Plan.ID
	other := journal{j.store, uuid4()}
	if _, err := other.load(ctx, id, s.Identity); err == nil {
		t.Fatal("claimed a live lease")
	}
	other.clock = func() time.Time { return testNow.Add(lease + time.Second) }
	loaded, err := other.load(ctx, id, s.Identity)
	if err != nil || compact(loaded.Plan) != compact(s.Plan) {
		t.Fatal("load", err)
	}
	if j.complete(ctx, id) == nil {
		t.Fatal("superseded writer completed journal")
	}
	if err := other.complete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := j.idle(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := j.load(ctx, id, s.Identity); err == nil {
		t.Fatal("replayed a completed scan")
	}
}

func TestJournalFailure(t *testing.T) {
	for _, scenario := range []string{"interrupted", "expired", "tampered", "missing", "identity", "index", "version", "secret"} {
		t.Run(scenario, func(t *testing.T) {
			db := &memoryJournal{}
			j, s := freezeSample(t, db)
			db.interrupted = scenario == "interrupted"
			if scenario == "version" {
				s.Version = 9
			}
			if scenario == "secret" {
				s.Plan.Scan["unexpected"] = j.key
			}
			ctx := t.Context()
			err := j.freeze(ctx, s, "45")
			switch scenario {
			case "interrupted":
				if err == nil || db.header["status"] != "uploading" {
					t.Fatal("sealed incomplete upload")
				}
				return
			case "version", "secret":
				if err == nil || db.header != nil {
					t.Fatal("acquired slot with unsafe inputs")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = j.release(ctx, s.Plan.ID); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "expired":
				j.clock = func() time.Time { return testNow.Add(replayWindow) }
			case "identity":
				s.Identity["revision"] = "other"
			case "tampered":
				db.rows[0]["payload"] = "dGFtcGVyZWQ="
			case "missing":
				db.rows = nil
			case "index":
				db.rows[0]["chunk_number"] = 2
			}
			if _, err := j.load(ctx, s.Plan.ID, s.Identity); err == nil || db.header["writer_token"] != nil {
				t.Fatal("unsafe replay or leaked lease", err)
			}
		})
	}
}
func TestReceiptMismatch(t *testing.T) {
	for _, scenario := range []string{"duplicate", "unknown", "negative"} {
		s := mockStore(t, func(r *http.Request, m Object) (int, any) {
			if r.Method != "GET" {
				t.Fatal("wrote before reconciling ledger")
			}
			row := Object{"company": "Test", "source_scope": "default", "result": receipt(0)}
			switch scenario {
			case "duplicate":
				return 200, []Object{row, row}
			case "unknown":
				row["source_scope"] = "missing"
			case "negative":
				row["result"] = receipt(-1)
			}
			return 200, []Object{row}
		})
		if _, err := s.execute(t.Context(), samplePlan(t, s), true, true); err == nil {
			t.Error("ledger", scenario)
		}
	}
}
