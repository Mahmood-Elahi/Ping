package ping

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCommandBoundaries(t *testing.T) {
	var output bytes.Buffer
	dir, err := filepath.Abs("../../config")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Setenv("SUPABASE_URL", "")
	t.Setenv("PING_ACQUISITION_RECEIPTS", "receipt.jsonl")
	t.Setenv("PING_WORKDAY_ADAPTIVE_SCHEDULER", "true")
	for _, args := range [][]string{
		{"validate"}, {"student", "--dry-run", "--as-of", timestamp(testNow)},
		{"dashboard", "--dry-run", "--skip-sheets", "--no-candidate-profile", "--no-freshness"},
		{"dashboard", "--audit", "--dry-run", "--locations", "Canada", "United States", "Remote"},
		{"search", "software", "--max-jobs", "7", "--scrapers", "linkedin", "company_careers", "--locations", "Canada", "Remote", "--dry-run"},
		{"linkedin", "software", "Canada", "--dry-run"},
	} {
		output.Reset()
		code := runCommand(t.Context(), args, dir, &output, io.Discard)
		var result Object
		if code != 0 || !decode(output.String(), &result) || integer(result["network_requests"]) != 0 {
			t.Fatal(args, output.String())
		}
		switch args[0] {
		case "validate":
			if integer(result["configured_sources"]) != 533 || integer(result["active_sources"]) != 532 || integer(result["active_platforms"]) != 41 || integer(result["discovery_only"]) != 27 || integer(result["reviewed_adapters"]) != 43 {
				t.Fatal(result)
			}
		case "search":
			if integer(result["max_jobs"]) != 3 || len(array(result["locations"])) != 2 {
				t.Fatal(result)
			}
		}
	}
	if files, err := os.ReadDir("."); err != nil || len(files) > 0 {
		t.Fatal("dry run wrote files", files, err)
	}
	id := uuid4()
	for _, args := range [][]string{{"dashboard", "--resume-sync", "bad"}, {"dashboard", "--resume-sync", id, "--audit"},
		{"dashboard", "--resume-sync", id, "--as-of", timestamp(testNow)}, {"dashboard", "--durable-sync", "--dry-run"},
		{"dashboard", "--durable-sync", "--resume-sync", id}, {"dashboard", "--as-of", "2026-01-01"},
		{"student", "--max-jobs", "0"}, {"student", "--locations"}, {"search", "software", "--scrapers", "bad"},
		{"linkedin", "--job-url", "https://other.invalid/jobs/view/123/"}, {"retention", "--execute"}, {"retention", "--batch-size", "5001"}} {
		if code := runCommand(t.Context(), args, dir, io.Discard, io.Discard); code != 2 {
			t.Fatal(args, code)
		}
	}
}

func dashboardFixture(t *testing.T) *pipeline {
	t.Helper()
	t.Setenv("GITHUB_SHA", strings.Repeat("a", 40))
	t.Setenv("GITHUB_RUN_ID", "556677")
	t.Setenv("GOOGLE_SHEET_ID", "local-example")
	t.Setenv("PING_WORKDAY_ADAPTIVE_SCHEDULER", "false")
	opts, err := parseOptions([]string{"dashboard", "--durable-sync"}, "../../config", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	opts.output = t.TempDir()
	cfg := testTiming(t)
	profile, err := LoadProfile(opts.profilePath)
	if err != nil {
		t.Fatal(err)
	}
	p := &pipeline{options: opts, started: time.Now(), outputWriter: io.Discard, diagnostic: io.Discard, timing: &cfg, original: Object{}}
	p.scan = scanner{targets: []Target{fakeBoard("Acme")}, workers: 1, student: true, now: testNow, wait: instant, profile: profile, observe: p.events.company}
	return p
}

func singleBoard(calls *int) http.RoundTripper {
	return roundTrip(func(r *http.Request) (*http.Response, error) {
		*calls++
		if r.URL.Host != "boards-api.greenhouse.io" || r.URL.Path != "/v1/boards/acme/jobs" {
			return nil, fmt.Errorf("unexpected fixture URL")
		}
		return reply(r, 200, `{"jobs":[{"title":"Software Intern","id":123,"location":{"name":"Toronto, Canada"},"content":"Synthetic job text","absolute_url":"https://boards.greenhouse.io/acme/jobs/123"},{"title":"Senior Engineer","id":124,"location":{"name":"Remote"},"content":"Synthetic job text","absolute_url":"https://boards.greenhouse.io/acme/jobs/124"}]}`), nil
	})
}

func TestDashboardTransaction(t *testing.T) {
	p := dashboardFixture(t)
	var stream bytes.Buffer
	p.events.stream = &stream
	path := filepath.Join(t.TempDir(), "receipts")
	receipts, err := startReceipts(path, p.scan.targets, false)
	if err != nil {
		t.Fatal(err)
	}
	p.scan.receipts, p.events.receipts = receipts, receipts
	calls, finalized, health, staged, ranked, formatted := 0, 0, 0, 0, 0, 0
	p.scan.transport = singleBoard(&calls)
	db := memoryJournal{}
	var ledger Object
	var published []string
	p.remote = mockStore(t, func(r *http.Request, m Object) (int, any) {
		name := strings.TrimPrefix(r.URL.Path, "/rest/v1/")
		switch name {
		case headerTable, chunkTable:
			return db.handle(r, m)
		case "tracked_jobs", "tracked_job_source_scopes":
			if r.URL.Query().Get("status") == "eq.active" {
				return 200, []Object{{"source_key": "example", "company": "Acme", "title": "Software Intern", "first_seen_at": iso(testNow), "status": "active"}}
			}
			if p.resume != "" {
				t.Fatal("state retrieval on replay")
			}
			return 200, []Object{}
		case "job_source_health":
			if r.Method == "GET" {
				if p.resume != "" {
					t.Fatal("acquiring on replay")
				}
				return 200, []Object{}
			}
			health++
			var rows []Object
			if json.NewDecoder(r.Body).Decode(&rows) != nil || len(rows) != 1 || field(rows[0], "last_successful_authoritative_inventory") != iso(testNow) {
				t.Fatal(rows)
			}
			return 201, rows
		case "scan_source_syncs":
			if r.URL.Query().Get("offset") == "0" {
				return 200, []Object{{"company": "Acme", "source_scope": "default", "result": receipt(2)}}
			}
			return 200, []Object{}
		case "rpc/begin_student_job_source_sync":
			if db.header["status"] != "pending" || m["p_reconcile_absence"] != true || integer(m["p_expected_rows"]) != 2 || integer(m["p_close_after_missing_runs"]) != 2 {
				t.Fatal(m, db.header)
			}
			return 200, Object{"status": "staging"}
		case "rpc/stage_student_job_source_chunk":
			staged++
			if at(m, "p_jobs.0.is_ranked_output") == true {
				ranked++
			}
			return 200, Object{"status": "staged"}
		case "rpc/finalize_student_job_source_sync":
			finalized++
			return 200, receipt(2)
		case "scan_runs":
			switch r.Method {
			case "POST":
				ledger = m
				if integer(ledger["jobs_retained"]) != 1 || integer(ledger["jobs_fetched"]) != 2 || integer(ledger["jobs_inserted"]) != 2 {
					t.Fatal(ledger)
				}
			case "PATCH":
				if field(m, "diagnostics.publication_status") == "published" && formatted != 1 {
					t.Fatal("premature status")
				}
				published = append(published, field(m, "diagnostics.publication_status"))
				maps.Copy(ledger, m)
			}
			return 200, []Object{ledger}
		default:
			t.Fatalf("unexpected endpoint %s", name)
			return 500, nil
		}
	})
	protected := true
	p.publisher = sampleSheet(t, func(r *http.Request, m Object) (int, any) {
		if r.Method == "GET" {
			sheets := []Object{}
			for i, name := range managedTabs {
				row := Object{"properties": Object{"title": name, "sheetId": i, "gridProperties": Object{"rowCount": 200, "columnCount": 30}}}
				if name == statusTab && protected {
					row["protectedRanges"] = []Object{{"protectedRangeId": 1}}
				}
				sheets = append(sheets, row)
			}
			return 200, Object{"sheets": sheets}
		}
		if protected {
			t.Fatal("protected sheet mutation")
		}
		if r.URL.Path == "/id:batchUpdate" {
			formatted++
		}
		return 200, Object{}
	})
	if err := p.synchronize(t.Context()); err == nil || !strings.Contains(err.Error(), "protected") {
		t.Fatal("expected publication failure", err)
	}
	if db.header["status"] != "pending" || db.header["writer_token"] != nil || ledger["success"] != false || integer(ledger["jobs_inserted"]) != 2 || at(ledger, "diagnostics.scan_success") != true {
		t.Fatal(db.header, ledger)
	}
	if files, err := os.ReadDir(p.output); err != nil || len(files) != 8 {
		t.Fatal(files, err)
	}
	p.resume, p.durable = field(db.header, "scan_id"), false
	p.scan.now = testNow.Add(24 * time.Hour)
	protected = false
	if err := p.synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = receipts.close(); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || finalized != 1 || staged != 2 || ranked != 1 || health != 2 || formatted != 1 || !slices.Equal(published, []string{"failed", "published"}) || db.header["status"] != "complete" || !p.scan.now.Equal(testNow) {
		t.Fatal(calls, finalized, staged, ranked, health, formatted, published, db.header, p.scan.now)
	}
	content, err := os.ReadFile(path)
	if err != nil || bytes.Contains(content, []byte("Acme")) || !bytes.Contains(content, []byte("acquisition_summary")) {
		t.Fatal("receipt boundary", err)
	}
	for _, secret := range []string{"Software Intern", "https://", "Synthetic job text", "local-example", "fixture-key-123"} {
		if strings.Contains(stream.String(), secret) || bytes.Contains(content, []byte(secret)) {
			t.Fatal("leaked job or credential")
		}
	}
	if !strings.Contains(stream.String(), `"type":"company"`) || !strings.Contains(stream.String(), `"type":"sync_summary"`) {
		t.Fatal(stream.String())
	}
}

func TestAuditPipeline(t *testing.T) {
	p := dashboardFixture(t)
	p.audit, p.durable = true, false
	calls := 0
	p.scan.transport = singleBoard(&calls)
	in, err := p.collect(t.Context(), emptyState())
	if err != nil || calls != 1 || len(in.ranked) != 1 || in.ranked[0]["first_seen_basis"] != "audit_reference_time" || len(in.observations) != 0 {
		t.Fatal(in.ranked, calls, err)
	}
	if _, err := os.Stat(filepath.Join(p.output, "jobsearch.db")); !os.IsNotExist(err) {
		t.Fatal("audit opened SQLite")
	}
}

func TestPublicDiagnostics(t *testing.T) {
	var b bytes.Buffer
	log := events{stream: &b}
	for _, bad := range []string{"fake\nname", "::warning::error", "\u202eprivate", "##[command]", ""} {
		log.company(1, Result{Target: Target{Name: bad}, State: "failed"})
	}
	if b.Len() != 0 {
		t.Fatal(b.String())
	}
	err := log.stage("company_scanning", func() error { return fmt.Errorf("secret fixture response") })
	if err == nil || strings.Contains(b.String(), "secret") || !strings.Contains(b.String(), "internal_failure") {
		t.Fatal(err, b.String())
	}
}

func TestProductionPreflight(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "account.json")
	if err := os.WriteFile(file, []byte(`{"type":"service_account","client_email":"local@example.invalid","private_key":"synthetic"}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_CREDENTIALS_PATH", file)
	t.Setenv("GOOGLE_SHEET_ID", "synthetic")
	t.Setenv("SUPABASE_URL", "https://database.invalid")
	t.Setenv("SUPABASE_SERVICE_ROLE_KEY", "test")
	p := pipeline{options: options{mode: "preflight", dir: "../../config", scrapers: []string{"company_careers"}}, outputWriter: io.Discard}
	if err := p.configure(); err != nil {
		t.Fatal(err)
	}
	if err := p.validate(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.scan.brands = p.scan.brands[:4]
	if err := p.validate(t.Context()); err == nil {
		t.Fatal("production preflight accepted missing mapping")
	}
}
