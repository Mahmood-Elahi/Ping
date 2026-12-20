package ping

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestSheetsRegistry(t *testing.T) {
	groups, err := loadIndustries("../../config/company_industries.yaml")
	if err != nil {
		t.Fatal(err)
	}
	targets, err := Registry("../../config", true, true)
	if err != nil {
		t.Fatal(err)
	}
	brands, err := loadBrands("../../config/company_parent_source_mappings.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p := publication{}
	for _, target := range targets {
		p.Companies = append(p.Companies, Object{"name": target.Name})
	}
	for _, b := range brands {
		p.Companies = append(p.Companies, Object{"name": b.Child})
	}
	api := sampleSheet(t, func(*http.Request, Object) (int, any) { t.Fatal("unexpected Sheets request"); return 0, nil })
	api.groups = groups
	if _, err = api.roster(p); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"nonexistent", "  1Password   Inc.  ", ""} {
		if _, err = api.publish(t.Context(), dashboardData{Jobs: []Object{{"company": c}}}, p, Timing{}, testNow); err == nil {
			t.Fatal("unmapped job", c)
		}
	}
}

func sampleSheet(t *testing.T, handler func(*http.Request, Object) (int, any)) *sheets {
	return &sheets{url: "https://sheets.invalid/id", groups: map[string]string{"acme": industries[0]}, window: 7,
		client: &http.Client{Transport: mockAPI(t, handler)}, tokens: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fixture-token"}), wait: instant}
}
func TestSheetsPublish(t *testing.T) {
	var clears, writes, states []string
	var formatted, resized bool
	api := sampleSheet(t, func(r *http.Request, m Object) (int, any) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" || strings.Contains(compact(m), "Applications") {
			t.Fatal("bad token or protected write")
		}
		switch r.URL.Path {
		case "/id":
			if r.Method != "GET" || !strings.Contains(r.URL.Query().Get("fields"), "protectedRanges") {
				t.Fatal("no preflight")
			}
			return 200, Object{"sheets": []Object{
				{"properties": Object{"sheetId": 0, "title": "Applications"}, "protectedRanges": []Object{{"protectedRangeId": 8}}},
				{"properties": Object{"sheetId": 1, "title": newJobs, "gridProperties": Object{"rowCount": 1, "columnCount": 1}}}}}
		case "/id:batchUpdate":
			items := array(m["requests"])
			if at(items, "0.addSheet") != nil {
				for i, item := range items {
					obj(at(item, "addSheet.properties"))["sheetId"] = i + 2
				}
				return 200, Object{"replies": items}
			}
			if len(items) == 1 {
				g := obj(at(items, "0.updateSheetProperties.properties.gridProperties"))
				resized = integer(g["columnCount"]) == 11 && integer(g["rowCount"]) == 13
			} else {
				formatted = len(items) == 154
			}
		case "/id/values:batchClear":
			clears = append(clears, str(at(m, "ranges.0")))
		case "/id/values:batchUpdate":
			area := field(m, "data.0.range")
			writes = append(writes, area)
			if m["valueInputOption"] != "RAW" {
				t.Fatal("formula execution")
			}
			switch area {
			case "'New Jobs'!A1":
				rows := array(at(m, "data.0.values"))
				if len(rows) != 3 || at(rows, "1.2") != "=literal" || at(rows, "1.8") != "Newly Posted / Recently Discovered" || at(rows, "1.9") != "Approx. 2026-12-18" || at(rows, "2.8") != "Recently Discovered" {
					t.Fatal(rows)
				}
			case "'System Status'!A1":
				state := field(m, "data.0.values.3.1")
				if state == "published" && !formatted {
					t.Fatal("published too early")
				}
				states = append(states, state)
			}
		default:
			t.Fatal(r.URL.Path)
		}
		return 200, Object{}
	})
	jobs := []Object{
		{"company": "Acme", "title": "hidden", "status": "closed"},
		{"company": "Acme", "title": "old", "first_seen_at": "2026-11-01", "score": 5},
		{"company": "Acme", "title": "stale", "discovery_only": true, "first_seen_at": timestamp(testNow), "score": 7},
		{"company": "Acme", "title": "=literal", "first_seen_at": timestamp(testNow), postedAt: timestamp(testNow.Add(-time.Hour)), "posting_date_basis": "relative", "score": 90},
	}
	p := publication{Companies: []Object{{"company": "Acme"}}}
	data := dashboardData{jobs, Object{"success": true, "diagnostics": Object{"publication_status": "publishing"}}}
	counts, err := api.publish(t.Context(), data, p, testTiming(t), testNow)
	if err != nil || !resized || !formatted || len(writes) != 11 || len(clears) != 10 || !slices.Equal(states, []string{"publishing", "published"}) || compact(counts) != `{"active_jobs":2,"companies":1,"new_jobs":2}` {
		t.Fatal(err, writes, clears, counts, states)
	}
	for i, title := range managedTabs {
		if clears[i] != "'"+title+"'" || writes[i] != clears[i]+"!A1" {
			t.Fatal(clears, writes)
		}
	}
}
func TestSheetsFailure(t *testing.T) {
	for _, status := range []int{200, 400, 429, 500, 501, 502, 503, 504} {
		calls := 0
		api := sampleSheet(t, func(r *http.Request, m Object) (int, any) {
			calls++
			if r.Method != "GET" {
				t.Fatal("mutation after preflight failure")
			}
			return status, Object{"error": "private credentials", "sheets": []Object{
				{"properties": Object{"sheetId": 0, "title": companiesTab}, "protectedRanges": []Object{{"protectedRangeId": 8}}}}}
		})
		_, err := api.publish(t.Context(), dashboardData{}, publication{}, Timing{}, testNow)
		want := 1
		if slices.Contains([]int{429, 500, 502, 503, 504}, status) {
			want = 3
		}
		if err == nil || strings.Contains(err.Error(), "private") || calls != want || status == 200 && !strings.Contains(err.Error(), "protected") {
			t.Fatal(status, calls, err)
		}
	}
	var waits []time.Duration
	calls := 0
	api := sampleSheet(t, func(*http.Request, Object) (int, any) { calls++; return 503, Object{} })
	api.wait = func(ctx context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	_, err := api.request(t.Context(), "add sheets", ":batchUpdate", Object{})
	if err == nil || calls != 1 {
		t.Fatal("retried creation")
	}
	_, err = api.request(t.Context(), "write", ":batchUpdate", Object{})
	if err == nil || !slices.Equal(waits, []time.Duration{time.Second / 2, time.Second}) {
		t.Fatal(waits, err)
	}
}
func TestSheetsAuth(t *testing.T) {
	pk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "account.json")
	key := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(pk)})
	account := Object{"type": "service_account", "client_email": "test@example.invalid", "private_key": string(key), "token_uri": "https://invalid.example/"}
	if err := os.WriteFile(path, []byte(compact(account)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_CREDENTIALS_PATH", path)
	t.Setenv("GOOGLE_SHEET_ID", "fixture")
	t.Setenv("NEW_JOB_WINDOW_DAYS", "0")
	if _, err := newSheets(t.Context(), "../../config", nil); err == nil {
		t.Fatal("invalid discovery window")
	}
	t.Setenv("NEW_JOB_WINDOW_DAYS", "7")
	count := 0
	client := &http.Client{Transport: mockAPI(t, func(r *http.Request, m Object) (int, any) {
		count++
		if count == 1 {
			if r.URL.String() != tokenURL || r.Method != "POST" || len(strings.Split(r.FormValue("assertion"), ".")) != 3 {
				t.Fatal("invalid token request")
			}
			return 200, Object{"access_token": "local-example", "expires_in": 3600}
		}
		if r.Header.Get("Authorization") != "Bearer local-example" || r.URL.Host != "sheets.googleapis.com" {
			t.Fatal("invalid Sheets authorization")
		}
		return 200, Object{"spreadsheetId": "fixture"}
	})}
	api, err := newSheets(t.Context(), "../../config", client)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := api.request(t.Context(), "metadata", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	if count != 3 {
		t.Fatalf("expected token reuse, got %d calls", count)
	}
}

func TestSheetsRejectUnauthorizedBatch(t *testing.T) {
	api := sampleSheet(t, func(req *http.Request, _ Object) (int, any) {
		if req.Method != "GET" {
			t.Fatalf("unapproved request sent to %s", req.URL.Path)
		}
		return 200, Object{"sheets": []Object{
			{"properties": Object{"title": "Applications", "sheetId": 0}},
			{"properties": Object{"title": newJobs, "sheetId": 5, "gridProperties": Object{"rowCount": 100, "columnCount": 20}}},
		}}
	})
	access := sheetAccess{}
	if _, err := api.executeSheetRequest(t.Context(), access, "read sheet protections", nil); err != nil {
		t.Fatal(err)
	}
	good := `{"updateSheetProperties":{"properties":{"sheetId":5,"gridProperties":{"frozenRowCount":1}},"fields":"gridProperties.frozenRowCount"}}`
	for _, tc := range []struct{ op, payload string }{
		{"format sheets", `{"requests":[` + good + `,{"deleteSheet":{"sheetId":0}}]}`},
		{"format sheets", `{"requests":[` + good + `],"includeSpreadsheetInResponse":true}`},
		{"format sheets", `{"requests":[{"setBasicFilter":{"filter":{"range":{"sheetId":0,"startRowIndex":0,"endRowIndex":2,"startColumnIndex":0,"endColumnIndex":1}}}}]}`},
		{"format sheets", `{"requests":[{"updateDimensionProperties":{"range":{"sheetId":0,"dimension":"ROWS","startIndex":0,"endIndex":1},"properties":{"pixelSize":30},"fields":"pixelSize"}}]}`},
		{"format sheets", `{"requests":[{"repeatCell":{"range":{"sheetId":5,"startRowIndex":0,"endRowIndex":1,"startColumnIndex":0,"endColumnIndex":1},"cell":{"userEnteredValue":{"formulaValue":"=1"}},"fields":"*"}}]}`},
		{"format sheets", `{"requests":[` + strings.Replace(good, "5", "0", 1) + `]}`},
		{"format sheets", `{"requests":[` + strings.Replace(good, "5", "999", 1) + `]}`},
		{"resize sheets", `{"requests":[` + good + `]}`},
		{"resize sheets", `{"requests":[{"updateSheetProperties":{"properties":{"sheetId":0,"gridProperties":{"rowCount":200}},"fields":"gridProperties.rowCount"}}]}`},
		{"resize sheets", `{"requests":[{"updateSheetProperties":{"properties":{"sheetId":5,"gridProperties":{"rowCount":1}},"fields":"gridProperties.rowCount"}}]}`},
		{"add sheets", `{"requests":[{"addSheet":{"properties":{"title":"Private","gridProperties":{"rowCount":100,"columnCount":10}}}}]}`},
		{"add sheets", `{"requests":[{"addSheet":{"properties":{"title":"Active Jobs","sheetId":0,"gridProperties":{"rowCount":100,"columnCount":10}}}}]}`},
		{"clear New Jobs", `{"ranges":["'Applications'"]}`},
		{"write New Jobs", `{"valueInputOption":"RAW","data":[{"range":"'Applications'!A1","values":[["x"]]}]}`},
	} {
		var input Object
		if !decode(tc.payload, &input) {
			t.Fatal(tc.payload)
		}
		if _, err := api.executeSheetRequest(t.Context(), access, tc.op, input); err != errProtocol {
			t.Fatal(tc, err)
		}
	}
}

func TestSheetsAdditionCannotClaimUnmanagedID(t *testing.T) {
	access := sheetAccess{0: {"title": "Applications", "sheetId": 0}}
	api := sampleSheet(t, func(_ *http.Request, m Object) (int, any) {
		obj(at(m, "requests.0.addSheet.properties"))["sheetId"] = 0
		return 200, Object{"replies": m["requests"]}
	})
	grid := Object{"rowCount": 100, "columnCount": 20}
	item := Object{"addSheet": Object{"properties": Object{"title": newJobs, "gridProperties": grid}}}
	_, err := api.executeSheetRequest(t.Context(), access, "add sheets", Object{"requests": []any{item}})
	if err != errProtocol || access.has(newJobs) {
		t.Fatal("reused ID", err)
	}
}
