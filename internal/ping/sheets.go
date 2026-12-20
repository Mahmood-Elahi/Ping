package ping

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"
)

const tokenURL = "https://oauth2.googleapis.com/token"

type sheets struct {
	url    string
	window int
	groups map[string]string
	tokens oauth2.TokenSource
	client *http.Client
	wait   func(context.Context, time.Duration) error
}

func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func newSheets(ctx context.Context, dir string, client *http.Client) (*sheets, error) {
	id := strings.TrimSpace(os.Getenv("GOOGLE_SHEET_ID"))
	path := expandHome(strings.TrimSpace(os.Getenv("GOOGLE_CREDENTIALS_PATH")))
	if !re("^[A-Za-z0-9_-]+$").MatchString(id) || path == "" {
		return nil, fmt.Errorf("valid GOOGLE_SHEET_ID and GOOGLE_CREDENTIALS_PATH required")
	}
	window, err := envInt("NEW_JOB_WINDOW_DAYS", 7)
	if err != nil {
		return nil, err
	}
	groups, err := loadIndustries(filepath.Join(dir, "company_industries.yaml"))
	if err != nil {
		return nil, err
	}
	invalid := errors.New("invalid Google service account at GOOGLE_CREDENTIALS_PATH")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, invalid
	}
	raw, err := os.ReadFile(path)
	var key Object
	if err != nil || !decode(string(raw), &key) || key["type"] != "service_account" || field(key, "client_email") == "" || field(key, "private_key") == "" {
		return nil, invalid
	}
	// The JSON credential supplies identity only. It cannot redirect an assertion.
	auth := jwt.Config{Email: field(key, "client_email"), PrivateKey: []byte(field(key, "private_key")), PrivateKeyID: field(key, "private_key_id"),
		TokenURL: tokenURL, Scopes: []string{"https://www.googleapis.com/auth/spreadsheets"}}
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second, CheckRedirect: noRedirect}
	}
	source := auth.TokenSource(context.WithValue(ctx, oauth2.HTTPClient, client))
	return &sheets{url: "https://sheets.googleapis.com/v4/spreadsheets/" + id, window: window, groups: groups, tokens: source, client: client, wait: delay}, nil
}

func (s *sheets) request(ctx context.Context, op, suffix string, input Object) (Object, error) {
	var payload string
	method := "GET"
	if input != nil {
		method = "POST"
		payload = compact(input)
	}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, s.url+suffix, strings.NewReader(payload))
		if err != nil {
			return nil, fmt.Errorf("invalid Google Sheets URL")
		}
		req.Header.Set("Content-Type", "application/json")
		token, err := s.tokens.Token()
		if err != nil || !token.Valid() {
			return nil, fmt.Errorf("the Google Sheets service account authorization failed")
		}
		token.SetAuthHeader(req)
		res, err := s.client.Do(req)
		if err != nil {
			var cert *tls.CertificateVerificationError
			if errors.As(err, &cert) {
				return nil, fmt.Errorf("the Google Sheets certificate verification failed")
			}
			err = transportFailure(ctx, op, err)
		} else {
			var raw []byte
			raw, err = serviceBody(ctx, res, op)
			if err == nil {
				var m Object
				if !decode(string(raw), &m) || m == nil {
					return nil, fmt.Errorf("invalid response from %s", op)
				}
				return m, nil
			}
		}
		// A lost creation acknowledgement could otherwise cause duplicate tabs.
		var e *serviceError
		if op == "add sheets" || attempt >= 2 || !errors.As(err, &e) {
			return nil, err
		}
		switch e.status {
		case 0, 429, 500, 502, 503, 504:
			if err = s.wait(ctx, 500*time.Millisecond<<attempt); err != nil {
				return nil, err
			}
		default:
			return nil, err
		}
	}
}

func (s *sheets) prepare(ctx context.Context, values tabValues) (map[string]int, error) {
	fields := "sheets(properties(sheetId,title,gridProperties(rowCount,columnCount)),protectedRanges(protectedRangeId))"
	m, err := s.request(ctx, "read sheet protections", "?fields="+url.QueryEscape(fields), nil)
	if err != nil {
		return nil, err
	}
	sheets := array(m["sheets"])
	invalid := errors.New("invalid worksheet metadata")
	if len(sheets) == 0 {
		return nil, invalid
	}
	ids, seen := map[string]int{}, map[int]bool{}
	var resize, add []Object
	var missing []string
	for _, item := range sheets {
		meta := obj(item)
		props := obj(meta["properties"])
		title := field(props, "title")
		id := integer(props["sheetId"])
		if _, exists := ids[title]; exists || id < 0 || title == "" || seen[id] {
			return nil, invalid
		}
		ids[title], seen[id] = id, true
		if !contains(title, managedTabs...) {
			continue
		}
		if ranges, ok := meta["protectedRanges"]; ok && (array(ranges) == nil || len(array(ranges)) != 0) {
			return nil, fmt.Errorf("managed worksheet is protected: %s", title)
		}
		n, c := integer(at(props, "gridProperties.rowCount")), integer(at(props, "gridProperties.columnCount"))
		if n < 1 || c < 1 {
			return nil, invalid
		}
		grid := Object{}
		if n < len(values[title]) {
			grid["rowCount"] = len(values[title]) + 10
		}
		if c < len(values[title][0]) {
			grid["columnCount"] = len(values[title][0])
		}
		if len(grid) > 0 {
			resize = append(resize, gridUpdate(id, grid))
		}
	}
	for _, title := range managedTabs {
		if _, ok := ids[title]; !ok {
			missing = append(missing, title)
			grid := Object{"rowCount": max(100, len(values[title])+10), "columnCount": len(values[title][0])}
			add = append(add, Object{"addSheet": Object{"properties": Object{"title": title, "gridProperties": grid}}})
		}
	}
	if len(add) > 0 {
		out, err := s.request(ctx, "add sheets", ":batchUpdate", Object{"requests": add})
		if err != nil {
			return nil, err
		}
		replies := array(out["replies"])
		if len(replies) != len(missing) {
			return nil, invalid
		}
		for i, title := range missing {
			p := obj(at(replies[i], "addSheet.properties"))
			id := integer(p["sheetId"])
			if p["title"] != title || id < 0 || seen[id] {
				return nil, invalid
			}
			ids[title], seen[id] = id, true
		}
	}
	if len(resize) > 0 {
		if _, err := s.request(ctx, "resize sheets", ":batchUpdate", Object{"requests": resize}); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func (s *sheets) write(ctx context.Context, title string, rows [][]any) error {
	// Keep large job tabs below typical Sheets request size recommendations.
	// Every retry addresses the same range. RAW preserves literal formula-like data.
	for start := 0; start < len(rows); {
		stop, size := start, 0
		for stop < len(rows) && size < 1500000 {
			size += len(compact(rows[stop])) + 1
			stop++
		}
		area := fmt.Sprintf("'%s'!A%d", title, start+1)
		data := Object{"valueInputOption": "RAW", "data": []Object{{"range": area, "values": rows[start:stop]}}}
		if _, err := s.request(ctx, "write "+title, "/values:batchUpdate", data); err != nil {
			return err
		}
		start = stop
	}
	return nil
}

func (s *sheets) publish(ctx context.Context, data dashboardData, p publication, cfg Timing, now time.Time) (Object, error) {
	values, err := p.tabs(data, s.groups, cfg, now, s.window)
	if err != nil {
		return nil, err
	}
	ids, err := s.prepare(ctx, values)
	if err != nil {
		return nil, err
	}
	for _, title := range managedTabs {
		if _, err = s.request(ctx, "clear "+title, "/values:batchClear", Object{"ranges": []string{"'" + title + "'"}}); err != nil {
			return nil, err
		}
		if err = s.write(ctx, title, values[title]); err != nil {
			return nil, err
		}
	}
	if _, err = s.request(ctx, "format sheets", ":batchUpdate", Object{"requests": values.formatting(ids)}); err != nil {
		return nil, err
	}
	final := append(values[statusTab][:1:1], p.statusRows(data.Latest, true)...)
	if err = s.write(ctx, statusTab, final); err != nil {
		return nil, err
	}
	return Object{"new_jobs": len(values[newJobs]) - 1, "active_jobs": len(values[activeJobs]) - 1, "companies": len(values[companiesTab]) - 1}, nil
}
