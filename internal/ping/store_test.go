package ping

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Route HTTP requests to an in-memory handler. No DNS or socket is needed.
func mockAPI(t *testing.T, handler func(*http.Request, Object) (int, any)) http.RoundTripper {
	t.Helper()
	return roundTrip(func(req *http.Request) (*http.Response, error) {
		t.Helper()
		var data Object
		if req.Body != nil {
			raw, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatal(err)
			}
			req.Body.Close()
			if strings.HasPrefix(string(raw), "{") && !decode(string(raw), &data) {
				t.Fatal("malformed JSON")
			}
			req.Body = io.NopCloser(strings.NewReader(string(raw)))
		}
		response := httptest.NewRecorder()
		status, value := handler(req, data)
		response.WriteHeader(status)
		if err := json.NewEncoder(response).Encode(value); err != nil {
			t.Fatal(err)
		}
		res := response.Result()
		res.Request = req
		return res, nil
	})
}

var testNow = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

func mockStore(t *testing.T, handler func(*http.Request, Object) (int, any)) *store {
	t.Helper()
	timing := testTiming(t)
	s := &store{threshold: 2, attempts: 3, chunkRows: 1, chunkBytes: 524288, endpoint: "https://database.invalid/rest/v1/", key: "fixture-key-123",
		clock: func() time.Time { return testNow }, wait: instant, retention: &timing.Retention, batchSize: 1000}
	s.client = &http.Client{Transport: mockAPI(t, func(r *http.Request, m Object) (int, any) {
		if r.URL.Host != "database.invalid" || !strings.HasPrefix(r.URL.Path, "/rest/v1/") || r.Header.Get("apikey") != s.key || r.Header.Get("Authorization") != "Bearer "+s.key {
			t.Fatalf("incorrect mock service request %s", r.URL.Path)
		}
		return handler(r, m)
	}), CheckRedirect: noRedirect}
	return s
}

func TestKeysetAndRetentionRead(t *testing.T) {
	calls := 0
	s := mockStore(t, func(r *http.Request, m Object) (int, any) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/rest/v1/tracked_jobs":
			calls++
			if calls == 1 {
				return 500, Object{"code": "57014", "message": "private data"}
			}
			if q.Get("limit") != "250" {
				t.Error(q)
			}
			if calls == 2 {
				if q.Get("source_key") != "" {
					t.Error("cursor advanced after timeout")
				}
				rows := []Object{}
				for i := range 250 {
					rows = append(rows, Object{"source_key": fmt.Sprintf("job%03d", i), "company": "Example", "source_scope": "default", "source_platform": "test", "first_seen_at": iso(testNow), "last_seen_at": iso(testNow)})
				}
				return 200, rows
			}
			if q.Get("source_key") != "gt.job249" {
				t.Error(q)
			}
			return 200, []Object{}
		case "/rest/v1/tracked_job_source_scopes":
			return 200, []Object{{"ownership_key": "owner", "source_key": "job000", "provider_source_key": "abc", "source_scope_key": "example::default"}}
		case "/rest/v1/rpc/maintain_student_job_retention":
			if m["p_execute"] != false || m["p_drop_stale"] != false || integer(m["p_max_job_age_days"]) != 60 {
				t.Error(m)
			}
			return 200, []Object{{"before": Object{}, "deleted": Object{}, "after": Object{}}}
		}
		t.Fatal("unexpected path", r.URL.Path)
		return 500, nil
	})
	state, err := s.state(t.Context())
	if err != nil || calls != 3 || len(state.Jobs) != 250 || field(state.Jobs["job000"], "scope_ownership.example::default.provider_source_key") != "abc" {
		t.Fatal(err, calls, len(state.Jobs))
	}
	if _, err := s.retentionPlan(t.Context(), testNow); err != nil {
		t.Fatal(err)
	}
}
func TestDashboardRows(t *testing.T) {
	timing := testTiming(t)
	s := mockStore(t, func(r *http.Request, _ Object) (int, any) {
		if strings.HasSuffix(r.URL.Path, "scan_runs") {
			return 200, []Object{{"success": true}}
		}
		q := r.URL.Query()
		if q.Get("status") != "eq.active" || q.Get("is_ranked_output") != "eq.true" || q.Get("select") != activeColumns {
			t.Error(q)
		}
		return 200, []Object{
			{"source_key": "new", "status": "active", "freshness_band": "stale", postedAt: iso(testNow)},
			{"source_key": "discovery", "first_seen_at": iso(testNow), postedAt: iso(testNow.Add(-35 * 24 * time.Hour))},
			{"source_key": "old", "first_seen_at": iso(testNow), postedAt: iso(testNow.Add(-65 * 24 * time.Hour))},
			{"source_key": "expired", closesAt: "2026-12-17"},
		}
	})
	data, err := s.dashboard(t.Context(), &timing, ptr(7))
	if err != nil || len(data.Jobs) != 2 || data.Jobs[0]["freshness_band"] != "new" || data.Jobs[1]["discovery_only"] != true {
		t.Fatal(err, data)
	}
}
func TestBadPages(t *testing.T) {
	for _, response := range []any{[]Object{{"source_key": "x"}, {"source_key": "x"}}, []Object{{}}, Object{}, nil, []any{5}} {
		s := mockStore(t, func(*http.Request, Object) (int, any) { return 200, response })
		if _, err := s.dashboard(t.Context(), nil, nil); err == nil {
			t.Errorf("accepted %v", response)
		}
	}
}
func samplePlan(t *testing.T, s *store) syncPlan {
	t.Helper()
	r := ready()
	r.Exclusions = map[string]int{}
	r.finalize(nil)
	p := ready()
	p.Target.SourceScope = "extra"
	p.Target.InventoryAuthority = "discovery_only"
	p.Jobs[0].Source = "other"
	p.finalize(nil)
	input := syncInput{report: report{Results: []Result{r, p}}, ranked: rowsOf(r.Jobs), observations: rowsOf(append(slices.Clone(r.Jobs), p.Jobs...)), started: testNow.Add(-time.Minute)}
	plan, err := s.prepare(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Scopes) != 2 || !plan.Scopes[0].absence() || plan.Scopes[1].absence() || len(plan.Scopes[0].Protected) != 1 || plan.Scopes[0].Rows[0]["is_ranked_output"] != true || plan.Scopes[1].Rows[0]["is_ranked_output"] != false {
		t.Fatal("scope authority", plan)
	}
	return plan
}
func receipt(n int) Object {
	return Object{"inserted": n, "updated": 0, "unchanged": 0, "closed": 0, "missing_incremented": 0, "heartbeat_writes": 1}
}
func TestResumeAndCommit(t *testing.T) {
	var plan syncPlan
	var firstChunk string
	chunks, begin, finalize, ledger := 0, 0, 0, 0
	s := mockStore(t, func(r *http.Request, m Object) (int, any) {
		switch strings.TrimPrefix(r.URL.Path, "/rest/v1/") {
		case "scan_source_syncs":
			if r.URL.Query().Get("offset") == "0" {
				return 200, []Object{{"company": "Test", "source_scope": "default", "result": receipt(3)}}
			}
			return 200, []Object{}
		case "rpc/begin_student_job_source_sync":
			begin++
			if m["p_reconcile_absence"] != false || m["p_source_scope"] != "extra" || m["p_sync_id"] != uuid5(plan.ID, "test::extra") || integer(m["p_expected_chunks"]) != 1 {
				t.Error(m)
			}
			return 200, Object{"status": "staging"}
		case "rpc/stage_student_job_source_chunk":
			chunks++
			jobs := compact(m["p_jobs"])
			if m["p_payload_hash"] != digest(jobs) || integer(m["p_chunk_bytes"]) != len(jobs) {
				t.Error("chunk accounting")
			}
			if chunks == 1 {
				firstChunk = compact(m)
				return 503, Object{}
			}
			if compact(m) != firstChunk {
				t.Fatal("retry changed staged content")
			}
			return 200, Object{"status": "staged"}
		case "rpc/finalize_student_job_source_sync":
			finalize++
			if finalize == 1 {
				return 504, Object{}
			}
			if m["p_sync_id"] != uuid5(plan.ID, "test::extra") {
				t.Fatal("session changed")
			}
			return 200, []Object{receipt(1)}
		case "scan_runs":
			if r.Method == "PATCH" {
				if _, ok := m["jobs_inserted"]; ok {
					t.Error("publication overwrote scan counts")
				}
				if m["success"] != false || m["failure_stage"] != "google_sheets_publication" {
					t.Error(m)
				}
			} else {
				ledger++
				if integer(m["jobs_inserted"]) != 4 || integer(at(m, "diagnostics.source_sync.heartbeat_writes")) != 2 || m["id"] != plan.ID {
					t.Error(m)
				}
			}
			return 200, []Object{m}
		}
		t.Fatal("unexpected path", r.URL.Path)
		return 500, nil
	})
	plan = samplePlan(t, s)
	result, err := s.execute(t.Context(), plan, true, true)
	if err != nil || chunks != 2 || begin != 1 || finalize != 2 || ledger != 1 {
		t.Fatal(err, begin, chunks, finalize, ledger)
	}
	if err = s.publicationStatus(t.Context(), plan.ID, "failed", result.diagnostics, time.Second); err != nil {
		t.Fatal(err)
	}
}
func TestPermanentFailureAborts(t *testing.T) {
	calls := []string{}
	s := mockStore(t, func(r *http.Request, m Object) (int, any) {
		name := strings.TrimPrefix(r.URL.Path, "/rest/v1/rpc/")
		calls = append(calls, name)
		switch name {
		case "begin_student_job_source_sync":
			return 200, Object{"status": "staging"}
		case "stage_student_job_source_chunk":
			return 400, Object{"message": "fixture-key-123 private row"}
		case "abort_student_job_source_sync":
			return 200, true
		}
		t.Fatal(name)
		return 500, nil
	})
	_, err := s.execute(t.Context(), samplePlan(t, s), true, false)
	if err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "fixture-key") || !slices.Equal(calls, []string{"begin_student_job_source_sync", "stage_student_job_source_chunk", "abort_student_job_source_sync"}) {
		t.Fatal(calls, err)
	}
}
func TestPlanSafeguards(t *testing.T) {
	s := mockStore(t, func(*http.Request, Object) (int, any) { t.Fatal("unplanned request"); return 0, nil })
	r := ready()
	r.finalize(nil)
	observation := r.Jobs[0].fields()
	observation[postedAt] = iso(testNow.AddDate(0, 0, -70))
	in := syncInput{report: report{Results: []Result{r}}, observations: []Object{observation}, started: testNow}
	p, err := s.prepare(in)
	if err != nil || len(p.Scopes[0].Rows) != 0 || len(p.Scopes[0].Protected) != 1 {
		t.Fatal(err, p)
	}
	observation["posting_date_corrected"] = true
	p, err = s.prepare(in)
	if err != nil || p.Corrections != 1 || len(p.Scopes[0].Rows) != 1 {
		t.Fatal(err, p)
	}
	p.Scopes[0].Rows[0]["source_scope_key"] = "other::default"
	if _, err := s.execute(t.Context(), p, true, false); err == nil {
		t.Error("staged a row outside the session scope")
	}
	p = samplePlan(t, s)
	p.Scopes[0].Checkpoint = Object{"source_scope_key": "other::default"}
	if p.validate() == nil {
		t.Fatal("cross-scope checkpoint accepted")
	}
	for _, flag := range []string{"SUPABASE_SYNC_CHUNK_ROWS", "SUPABASE_SYNC_CHUNK_BYTES", "SUPABASE_RETENTION_BATCH_SIZE", "CLOSE_AFTER_MISSING_RUNS"} {
		t.Run(flag, func(t *testing.T) {
			t.Setenv("SUPABASE_URL", "https://database.invalid")
			t.Setenv("SUPABASE_SERVICE_ROLE_KEY", "fixture-key")
			n := 999999
			if flag == "CLOSE_AFTER_MISSING_RUNS" {
				n = 1
			}
			t.Setenv(flag, strconv.Itoa(n))
			if _, err := newStore(nil); err == nil {
				t.Fatal("accepted unsafe setting")
			}
		})
	}
}

func TestAdministrativeRPCBoundaries(t *testing.T) {
	var calls int
	s := mockStore(t, func(r *http.Request, m Object) (int, any) {
		calls++
		switch r.URL.Path {
		case "/rest/v1/source_incremental_checkpoints":
			if r.Method != "GET" || r.URL.Query().Get("select") != checkpointColumns {
				t.Fatal("checkpoint read")
			}
			row := Object{"source_scope_key": "scope", "provider_identity": "test", "strategy_version": "1", "config_fingerprint": "cfg"}
			if calls == 2 {
				return 200, []Object{row, row}
			}
			return 200, []Object{row}
		case "/rest/v1/rpc/retire_student_job_source_scope":
			key, _ := scopeKey("Example", "engineering")
			if r.Method != "POST" || m["p_source_scope_key"] != key || m["p_approved_by"] != "reviewer" || m["p_retired_at"] != iso(testNow) {
				t.Fatal(m)
			}
			return 200, Object{"retired": true}
		}
		t.Fatal("unexpected request")
		return 500, nil
	})
	if rows, err := s.checkpoints(t.Context()); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	if _, err := s.checkpoints(t.Context()); err == nil {
		t.Fatal("duplicate checkpoint accepted")
	}
	if _, err := s.retire(t.Context(), "Example", "engineering", "", "", testNow); err == nil || calls != 2 {
		t.Fatal("unguarded retirement")
	}
	if _, err := s.retire(t.Context(), "Example", "engineering", "reviewed removal", "reviewer", testNow); err != nil || calls != 3 {
		t.Fatal(err)
	}
}

func TestHealthFailureAfterCommit(t *testing.T) {
	s := mockStore(t, func(r *http.Request, m Object) (int, any) {
		if r.Method != "PATCH" || r.URL.Query().Get("id") != "eq.example" || m["jobs_inserted"] != nil || m["success"] != false || m["failure_stage"] != "source_health_persistence" || at(m, "diagnostics.scan_success") != true {
			t.Fatal(m)
		}
		return 200, []Object{m}
	})
	if err := s.publicationStatus(t.Context(), "example", "health_failed", Object{}, time.Second); err != nil {
		t.Fatal(err)
	}
}
