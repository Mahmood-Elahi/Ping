package ping

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"maps"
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

func (s *sheets) roster(p publication) ([]Object, error) {
	rows := make([]Object, len(p.Companies))
	for i, m := range p.Companies {
		name := field(m, "name", "company")
		group := s.groups[industryKey(name)]
		if group == "" {
			return nil, fmt.Errorf("missing industry for %q", name)
		}
		rows[i] = maps.Clone(m)
		rows[i]["industry"] = group
	}
	return rows, nil
}

func (s *sheets) publish(ctx context.Context, data dashboardData, p publication, cfg Timing, now time.Time) (Object, error) {
	roster, err := s.roster(p)
	if err != nil {
		return nil, err
	}
	w := reviewer()
	defer w.Close()
	_, err = w.batches(ctx, "sheet_jobs", Object{}, len(data.Jobs), func(i int) any {
		m := maps.Clone(data.Jobs[i])
		maps.Copy(m, cfg.posting(m, now))
		m["recently_discovered"] = discovered(m, now, s.window)
		m["industry"] = s.groups[industryKey(field(m, "company"))]
		if t := sheetTime(m["first_seen_at"]); !t.IsZero() {
			m["first_seen_at"] = timestamp(t)
			m["seen_micros"] = t.UnixMicro()
		} else {
			m["first_seen_at"] = ""
		}
		return m
	}, func(_ int, v any) error {
		if v != true {
			return errProtocol
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	latest := maps.Clone(data.Latest)
	if latest == nil {
		latest = Object{}
	}
	for _, k := range []string{"started_at", "completed_at"} {
		latest[k] = sheetTimestamp(latest[k])
	}
	args := Object{"roster": roster, "statuses": p.Statuses, "coverage": p.Coverage, "latest": latest}
	if p.Statuses == nil {
		args["statuses"] = Object{}
	}
	if p.Coverage == nil {
		args["coverage"] = Object{}
	}
	access := sheetAccess{}
	for op := "publish"; ; op = "sheet_reply" {
		step, err := w.evaluate(ctx, op, args)
		if err != nil {
			return nil, err
		}
		done, ok := step["done"].(bool)
		value := obj(step["value"])
		if !ok || value == nil {
			return nil, errProtocol
		}
		if done {
			for _, k := range []string{"new_jobs", "active_jobs", "companies"} {
				if integer(value[k]) < 0 {
					return nil, errProtocol
				}
			}
			return value, nil
		}
		args, err = s.executeSheetRequest(ctx, access, field(value, "op"), obj(value["input"]))
		if err != nil {
			return nil, err
		}
	}
}

// The worker never receives credentials, the destination or an arbitrary
// request URL. Go binds operation names to a fixed Sheets API surface.
func (s *sheets) executeSheetRequest(ctx context.Context, access sheetAccess, op string, input Object) (Object, error) {
	const fields = "sheets(properties(sheetId,title,gridProperties(rowCount,columnCount)),protectedRanges(protectedRangeId))"
	if op == "read sheet protections" && input == nil && len(access) == 0 {
		meta, err := s.request(ctx, op, "?fields="+url.QueryEscape(fields), nil)
		if err != nil {
			return nil, err
		}
		for _, sheet := range array(meta["sheets"]) {
			props := obj(obj(sheet)["properties"])
			title, _ := props["title"].(string)
			if ranges, ok := obj(sheet)["protectedRanges"]; ok && contains(title, managedTabs...) && (array(ranges) == nil || len(array(ranges)) != 0) {
				return nil, errors.New("managed worksheet is protected")
			}
			if !access.remember(props) {
				return nil, errProtocol
			}
		}
		if len(access) == 0 {
			return nil, errProtocol
		}
		return meta, nil
	}
	if input == nil || len(access) == 0 {
		return nil, errProtocol
	}
	if contains(op, "add sheets", "resize sheets", "format sheets") {
		requests := array(input["requests"])
		if len(input) != 1 || len(requests) == 0 || !access.allowedBatch(op, requests) {
			return nil, errProtocol
		}
		result, err := s.request(ctx, op, ":batchUpdate", input)
		if err != nil || op == "format sheets" {
			return result, err
		}
		replies := array(result["replies"])
		if op == "add sheets" && len(replies) != len(requests) {
			return nil, errProtocol
		}
		for i, item := range requests {
			if op == "add sheets" {
				props := obj(at(replies[i], "addSheet.properties"))
				if props["title"] != at(item, "addSheet.properties.title") || !access.remember(props) {
					return nil, errProtocol
				}
			} else {
				props := obj(at(item, "updateSheetProperties.properties"))
				maps.Copy(obj(access[integer(props["sheetId"])]["gridProperties"]), obj(props["gridProperties"]))
			}
		}
		return result, nil
	}
	verb, title, _ := strings.Cut(op, " ")
	if !contains(title, managedTabs...) || !access.has(title) {
		return nil, errProtocol
	}
	quoted := "'" + title + "'"
	switch verb {
	case "clear":
		if len(input) == 1 && len(array(input["ranges"])) == 1 && at(input, "ranges.0") == quoted {
			return s.request(ctx, op, "/values:batchClear", input)
		}
	case "write":
		data := obj(at(input, "data.0"))
		area, _ := data["range"].(string)
		row, ok := strings.CutPrefix(area, quoted+"!A")
		if ok && len(input) == 2 && len(data) == 2 && array(data["values"]) != nil &&
			re(`^[1-9][0-9]*$`).MatchString(row) && input["valueInputOption"] == "RAW" && len(array(input["data"])) == 1 {
			return s.request(ctx, op, "/values:batchUpdate", input)
		}
	}
	return nil, errProtocol
}
