package ping

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type store struct {
	endpoint, key                                         string
	client                                                *http.Client
	wait                                                  func(context.Context, time.Duration) error
	clock                                                 func() time.Time
	threshold, attempts, chunkRows, chunkBytes, batchSize int
	retry                                                 time.Duration
	retention                                             *Retention
}

func envInt(key string, fallback int) (int, error) {
	s := strings.TrimSpace(os.Getenv(key))
	if s == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return n, nil
}
func envDuration(key string, fallback time.Duration, zero bool) (time.Duration, error) {
	s := strings.TrimSpace(os.Getenv(key))
	if s == "" {
		return fallback, nil
	}
	seconds, err := strconv.ParseFloat(s, 64)
	d := time.Duration(seconds * 1e9)
	if err != nil || math.IsNaN(seconds) || seconds < 0 || d < 0 || d == 0 && !zero {
		return 0, fmt.Errorf("invalid duration in %s", key)
	}
	return d, nil
}
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func newStore(timing *Timing) (*store, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(os.Getenv("SUPABASE_URL")), "/")
	key := strings.TrimSpace(os.Getenv("SUPABASE_SERVICE_ROLE_KEY"))
	u, err := url.Parse(endpoint)
	if err != nil || !HTTPS(endpoint) || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || key == "" {
		return nil, fmt.Errorf("valid SUPABASE_URL and SUPABASE_SERVICE_ROLE_KEY required")
	}
	timeout, err := envDuration("SUPABASE_REQUEST_TIMEOUT_SECONDS", 120*time.Second, false)
	if err != nil {
		return nil, err
	}
	s := &store{endpoint: endpoint + "/rest/v1/", key: key, threshold: 2, clock: time.Now, wait: delay, client: &http.Client{Timeout: timeout, CheckRedirect: noRedirect}}
	s.retry, err = envDuration("SUPABASE_SYNC_RETRY_DELAY_SECONDS", 500*time.Millisecond, true)
	if err != nil {
		return nil, err
	}
	for _, v := range []struct {
		name   string
		n      int
		target *int
	}{
		{"SUPABASE_SYNC_MAX_ATTEMPTS", 3, &s.attempts}, {"SUPABASE_SYNC_CHUNK_ROWS", 200, &s.chunkRows},
		{"SUPABASE_SYNC_CHUNK_BYTES", 524288, &s.chunkBytes}, {"SUPABASE_RETENTION_BATCH_SIZE", 1000, &s.batchSize},
	} {
		*v.target, err = envInt(v.name, v.n)
		if err != nil {
			return nil, err
		}
	}
	if timing != nil {
		s.threshold = timing.Removal.Scans
		s.retention = &timing.Retention
	} else {
		s.threshold, err = envInt("CLOSE_AFTER_MISSING_RUNS", 2)
	}
	if err != nil || s.threshold < 2 || s.batchSize > 5000 || s.chunkRows > 200 || s.chunkBytes > 524288 {
		return nil, fmt.Errorf("unsafe lifecycle threshold or retention batch size")
	}
	return s, nil
}

// Never include a request URL, row, credential or server-supplied message in
// an error. In particular, PostgREST details can include the complete row.
type serviceError struct {
	operation          string
	status             int
	timeout, transient bool
}

func (e *serviceError) Error() string {
	class := "rejected"
	if e.timeout {
		class = "timeout"
	} else if e.transient {
		class = "temporary failure"
	}
	return fmt.Sprintf("%s: %s (HTTP %d)", e.operation, class, e.status)
}
func transportFailure(ctx context.Context, operation string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var netErr net.Error
	timeout := errors.As(err, &netErr) && netErr.Timeout()
	return &serviceError{operation: operation, transient: true, timeout: timeout}
}
func serviceBody(ctx context.Context, response *http.Response, op string) ([]byte, error) {
	defer response.Body.Close()
	const maxReply = 64 << 20
	b, err := io.ReadAll(io.LimitReader(response.Body, maxReply+1))
	if err != nil {
		return nil, transportFailure(ctx, op, err)
	}
	if len(b) > maxReply {
		return nil, fmt.Errorf("oversized response to %s", op)
	}
	status := response.StatusCode
	if status < 200 || status >= 300 {
		var details Object
		_ = json.Unmarshal(b, &details)
		timeout := status == 408 || field(details, "code") == "57014" || strings.Contains(fold(field(details, "message")), "timed out")
		temporary := timeout || status == 429 || status >= 500
		return nil, &serviceError{op, status, timeout, temporary}
	}
	return b, nil
}
func (s *store) request(ctx context.Context, method, path string, params url.Values, data any, prefer string) (any, error) {
	endpoint := s.endpoint + path
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}
	var body io.Reader
	if data != nil {
		body = strings.NewReader(compact(data))
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("invalid Supabase endpoint")
	}
	req.Header.Set("apikey", s.key)
	req.Header.Set("Authorization", "Bearer "+s.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if prefer != "" {
		req.Header.Set("Prefer", prefer)
	}
	res, err := s.client.Do(req)
	op := "Supabase " + path
	if err != nil {
		return nil, transportFailure(ctx, op, err)
	}
	b, err := serviceBody(ctx, res, op)
	if err != nil {
		return nil, err
	}
	var out any
	if !decode(string(b), &out) {
		return nil, fmt.Errorf("invalid %s response", op)
	}
	return out, nil
}
func (s *store) table(ctx context.Context, method, path string, q url.Values, data any) ([]Object, error) {
	pref := ""
	if method != "GET" {
		pref = "return=representation"
	}
	if q.Get("on_conflict") != "" {
		pref += ",resolution=merge-duplicates"
	}
	value, err := s.request(ctx, method, path, q, data, pref)
	if err != nil {
		return nil, err
	}
	list := array(value)
	if list == nil {
		return nil, fmt.Errorf("expected %s rows", path)
	}
	rows := make([]Object, len(list))
	for i, v := range list {
		rows[i] = obj(v)
		if rows[i] == nil {
			return nil, fmt.Errorf("invalid %s row", path)
		}
	}
	return rows, nil
}
func (s *store) upsert(ctx context.Context, table, key string, data any) error {
	_, err := s.table(ctx, "POST", table, url.Values{"on_conflict": {key}}, data)
	return err
}
func (s *store) retryAfter(ctx context.Context, err error, attempt int) error {
	var failure *serviceError
	if attempt >= s.attempts || !errors.As(err, &failure) || !failure.transient {
		return err
	}
	return s.wait(ctx, s.retry<<min(16, attempt-1))
}
func (s *store) rpc(ctx context.Context, name string, data Object, retry bool) (Object, error) {
	for attempt := 1; ; attempt++ {
		value, err := s.request(ctx, "POST", "rpc/"+name, nil, data, "")
		if err != nil {
			if !retry {
				return nil, err
			}
			if err = s.retryAfter(ctx, err, attempt); err != nil {
				return nil, err
			}
			continue
		}
		if a := array(value); len(a) == 1 {
			value = a[0]
		}
		if obj(value) == nil {
			return nil, fmt.Errorf("invalid Supabase %s result", name)
		}
		return obj(value), nil
	}
}
func (s *store) validate(ctx context.Context) error {
	for _, check := range [][2]string{
		{"tracked_jobs", "id"}, {"scan_runs", "id,failure_stage,diagnostics"}, {"scan_source_syncs", "scan_id"},
		{"job_sync_sessions", "sync_id,status,source_scope_key"}, {"job_sync_chunks", "sync_id,chunk_number"},
		{"job_sync_stage", "sync_id,source_key,source_scope_key"}, {"tracked_job_source_scopes", "ownership_key,source_scope_key"},
		{"source_scope_retirements", "source_scope_key,approved_by,retired_at"}, {"source_incremental_checkpoints", "source_scope_key,provider_identity"},
		{"job_source_health", "source_key,cooldown_until"}, {"applications", "job_id"},
	} {
		if _, err := s.table(ctx, "GET", check[0], url.Values{"select": {check[1]}, "limit": {"1"}}, nil); err != nil {
			return err
		}
	}
	return nil
}
func (s *store) retentionPlan(ctx context.Context, asOf time.Time) (Object, error) {
	r := s.retention
	if r == nil || s.batchSize < 1 || s.batchSize > 5000 || s.chunkRows > 200 || s.chunkBytes > 524288 {
		return nil, fmt.Errorf("invalid retention configuration")
	}
	plan, err := s.rpc(ctx, "maintain_student_job_retention", Object{
		"p_execute": false, "p_as_of": iso(asOf), "p_max_job_age_days": r.MaxAge, "p_drop_stale": false,
		"p_removed_job_retention_days": r.RemovedDays, "p_sync_history_retention_days": r.HistoryDays, "p_batch_size": s.batchSize}, false)
	if err != nil {
		return nil, err
	}
	for _, k := range []string{"before", "deleted", "after"} {
		if obj(plan[k]) == nil {
			return nil, fmt.Errorf("incomplete retention report")
		}
	}
	return plan, nil
}

// Only the explicit operator command may call this RPC. Ordinary collection
// never treats a missing registry row as retirement.
func (s *store) retire(ctx context.Context, company, scope, reason, reviewer string, when time.Time) (Object, error) {
	key, err := scopeKey(company, scope)
	if err != nil || strings.TrimSpace(scope) == "" || len(strings.TrimSpace(reason)) < 8 || len(strings.TrimSpace(reviewer)) < 2 || when.IsZero() {
		return nil, fmt.Errorf("invalid source retirement evidence")
	}
	return s.rpc(ctx, "retire_student_job_source_scope", Object{"p_company": company, "p_source_scope": scope, "p_source_scope_key": key, "p_reason": reason, "p_approved_by": reviewer, "p_retired_at": iso(when)}, false)
}
