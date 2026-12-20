package ping

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/net/publicsuffix"
	"golang.org/x/text/encoding/charmap"
	"unicode/utf8"
)

type adapter func(*scan) error
type scan struct {
	review    *Worker
	boardHold *atomic.Bool
	browser   browserTransport
	*Result
	ctx          context.Context
	client       *http.Client
	clock        func() time.Time
	wait         func(context.Context, time.Duration) error
	throttle     *throttle
	lane         *admission
	laneStop     string
	budget       int
	retried      bool
	providerHeld bool
	emit         func(string, Object)
}

func delay(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func newScan(ctx context.Context, t Target, rt http.RoundTripper, th *throttle) *scan {
	jar, _ := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	client := &http.Client{Transport: rt, Timeout: 20 * time.Second, Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	budget := t.ProtocolRequestBudget
	if t.Family() == "workday" {
		budget = min(2000, t.WorkdayRequestBudget)
	}
	if th == nil {
		th = newThrottle()
	}
	return &scan{Result: &Result{Target: t, Exclusions: map[string]int{}}, ctx: ctx, client: client, clock: time.Now, wait: delay, throttle: th, budget: budget, emit: func(string, Object) {}}
}

type response struct {
	body   string
	header http.Header
	url    string
	status int
}

func (r response) object() (Object, error) {
	var v Object
	if !decode(r.body, &v) || v == nil {
		return nil, errSchema
	}
	return v, nil
}
func decode(s string, v any) bool {
	d := json.NewDecoder(strings.NewReader(strings.TrimPrefix(s, "\ufeff")))
	d.UseNumber()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}
func query(raw string, p Object) string {
	u, e := url.Parse(raw)
	if e != nil || len(p) == 0 {
		return raw
	}
	q := u.Query()
	for k, v := range p {
		if a, ok := v.([]string); ok {
			q[k] = a
		} else if v != nil {
			q.Set(k, fmt.Sprint(v))
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}
func (s *scan) get(raw string, p Object) (response, error) {
	return s.request("GET", query(raw, p), nil, nil, true)
}
func (s *scan) post(raw string, p any) (response, error) { return s.request("POST", raw, p, nil, true) }
func (s *scan) detail(raw string) (response, error)      { return s.request("GET", raw, nil, nil, false) }
func (s *scan) fetch(raw string, p Object) (Object, error) {
	r, e := s.get(raw, p)
	if e != nil {
		return nil, e
	}
	return r.object()
}
func (s *scan) send(raw string, p any) (Object, error) {
	r, e := s.post(raw, p)
	if e != nil {
		return nil, e
	}
	return r.object()
}

var errBlocked = errors.New("authentication_or_block")
var errStale = errors.New("source_stale")
var wdListing = regexp.MustCompile(`^https://[a-z0-9-]+\.wd[0-9]+\.myworkdayjobs\.com/wday/cxs/[A-Za-z0-9_-]+/[A-Za-z0-9_-]+/jobs$`)

// Check both sides of the pacing wait. A reservation can expire during it.
func (s *scan) laneBlocked() bool {
	s.laneStop = s.lane.budgetReason(s.clock())
	return s.laneStop != ""
}

func (s *scan) request(method, raw string, data any, headers map[string]string, listing bool) (response, error) {
	if !HTTPS(raw) {
		return response{}, errIdentity
	}
	wd := method == "POST" && s.Target.Family() == "workday"
	if wd && !wdListing.MatchString(raw) {
		return response{}, errIdentity
	}
	var body []byte
	switch v := data.(type) {
	case nil:
	case string:
		body = []byte(v)
	case url.Values:
		body = []byte(v.Encode())
	default:
		body = []byte(compact(v))
	}
	attempt := 0
	original := raw
	redirects := 0
	for {
		if s.ctx.Err() != nil {
			return response{}, s.ctx.Err()
		}
		if s.providerHeld || s.boardHold != nil && s.boardHold.Load() {
			return response{}, errPause
		}
		if s.Requests >= s.budget || listing && s.PagesRequested >= 1000 && !wd && s.Target.Family() != "eightfold" {
			return response{}, errLimit
		}
		req, e := http.NewRequestWithContext(s.ctx, method, raw, bytes.NewReader(body))
		if e != nil {
			return response{}, errIdentity
		}
		req.Header.Set("User-Agent", "job-radar/1.0")
		req.Header.Set("Accept", "application/json, text/html, application/xml;q=0.9, */*;q=0.8")
		if s.Target.Family() == "sap_successfactors" {
			req.Header.Set("User-Agent", "Mozilla/5.0")
			req.Header.Set("Accept", "text/html,application/xhtml+xml")
		}
		if data != nil {
			req.Header.Set("Content-Type", "application/json")
			if _, ok := data.(url.Values); ok {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		channel := method
		if wd {
			if s.HTTPStatus == 429 {
				return response{}, errHold
			}
			if s.lane != nil && s.laneBlocked() {
				return response{}, errLimit
			}
			until, e := s.throttle.admit(s.ctx, host(raw), s.clock, s.wait)
			if s.lane != nil && s.laneBlocked() {
				return response{}, errLimit
			}
			if e != nil {
				s.RetryAt = until
				return response{}, e
			}
			channel = "listing"
			if s.lane != nil {
				s.lane.posts++
				if s.lane.current.tier != "warm" {
					s.lane.probes++
				}
			}
			s.Posts++
		}
		s.Requests++
		if listing && (attempt == 0 || s.Target.Family() != "eightfold") {
			s.PagesRequested++
		}
		s.emit("dispatch", Object{"channel": channel, "ordinal": s.Requests})
		s.lastStage, s.lastMethod, s.lastPosition = "detail", method, nil
		if listing {
			s.lastStage = "listing"
		}
		start := s.clock()
		var post Object
		if wd {
			post = s.throttle.startPost(host(raw), start)
			if n, ok := obj(data)["offset"].(int); ok && n >= 0 && n <= 20000000 {
				s.lastPosition = Object{"kind": "offset", "value": n}
			}
		}
		res, e := s.client.Do(req)
		r := response{url: raw}
		retryAfter := false
		s.HTTPStatus = 0
		if wd && e != nil {
			s.finishPost(post, start, r, e)
		}
		if e == nil {
			r.status = res.StatusCode
			r.header = res.Header
			retryAfter = len(r.header.Values("Retry-After")) > 0 || len(r.header["retry-after"]) > 0
			s.HTTPStatus = r.status
			s.emit("response", Object{"status": r.status, "host_sha256": digest(host(raw)), "retry_after": retryAfter})
			family := s.Target.Family()
			holdOnPressure := contains(family, "greenhouse", "lever", "eightfold", "icims", "mcloud_cws", "sap_successfactors", "adp") ||
				family == "ashby" && s.Target.EndpointVariant == "posting_api_v1"
			if holdOnPressure && (r.status == 429 || retryAfter) {
				s.providerHeld = true
				if s.boardHold != nil {
					s.boardHold.Store(true)
				}
				res.Body.Close()
				return r, errTransient
			}
			if wd && (r.status == 429 || r.status == 503) {
				s.RetryAt = s.throttle.signal(host(raw), r.status, r.header.Get("Retry-After"), s.clock())
			}
			if wd {
				s.finishPost(post, start, r, nil)
			}
			if r.status >= 300 && r.status < 400 && method == "GET" && redirects < 3 {
				next := absolute(raw, res.Header.Get("Location"))
				if s.Target.redirect(original, next, listing) {
					redirects++
					res.Body.Close()
					s.Redirects++
					raw = next
					continue
				}
			}
			if res.Request == nil || res.Request.URL.String() != raw || family == "mcloud_cws" && res.Request.Response != nil || r.status >= 300 && r.status < 400 {
				res.Body.Close()
				s.Approved = ptr(false)
				return r, errIdentity
			}
			if listing {
				s.FinalURL = raw
				s.FinalHost = host(raw)
				s.Approved = ptr(true)
				s.OriginalURL = first(s.OriginalURL, raw)
			}
			if r.status == 200 {
				b, readErr := io.ReadAll(io.LimitReader(res.Body, int64(s.Target.MaxResponseBytes)+1))
				res.Body.Close()
				if len(b) > s.Target.MaxResponseBytes {
					s.Truncated = true
					if s.Target.Family() != "static_html" {
						return r, errLimit
					}
					b = b[:s.Target.MaxResponseBytes]
				}
				e = readErr
				if !utf8.Valid(b) {
					ct := strings.ToLower(r.header.Get("Content-Type"))
					if !strings.Contains(ct, "8859-1") && !strings.Contains(ct, "windows-1252") {
						return r, errSchema
					}
					b, e = charmap.Windows1252.NewDecoder().Bytes(b)
				}
				r.body = string(b)
			} else {
				res.Body.Close()
			}
		}
		if s.ctx.Err() != nil {
			return r, s.ctx.Err()
		}
		if e == nil && r.status == 200 {
			if listing {
				s.PagesCompleted++
			}
			return r, nil
		}
		if r.status == 404 || r.status == 410 {
			return r, errStale
		}
		if r.status == 401 || r.status == 403 || r.status == 407 || r.status == 451 {
			return r, errBlocked
		}
		transient := e != nil || r.status == 408 || r.status == 425 || r.status == 429 || r.status == 500 || r.status == 502 || r.status == 503 || r.status == 504
		if contains(s.Target.Family(), "source_xml", "static_html") && r.status == 202 {
			transient = true
		}
		if !transient {
			return r, errSchema
		}
		if s.Target.Family() == "first_party_json" || s.Target.Family() == "source_xml" {
			if attempt > 0 || s.Requests >= s.budget || s.Target.Family() == "source_xml" && r.status == 429 {
				return r, errTransient
			}
			attempt++
			pause := 250 * time.Millisecond
			if s.Target.Family() == "source_xml" {
				pause = 100 * time.Millisecond
			}
			if e = s.wait(s.ctx, pause); e != nil {
				return r, e
			}
			continue
		}
		if contains(s.Target.Family(), "sap_successfactors", "eightfold") && method == "GET" {
			if attempt > 0 {
				return r, errTransient
			}
			attempt++
			if e = s.wait(s.ctx, 500*time.Millisecond); e != nil {
				return r, e
			}
			continue
		}
		if s.Target.Family() == "eightfold" {
			return r, errTransient
		}
		if s.Target.Family() == "static_html" {
			if attempt > 0 || r.status == 429 || s.Target.ListingURL == yycURL || retryAfter || s.Requests >= s.budget {
				return r, errTransient
			}
			attempt++
			if e = s.wait(s.ctx, 100*time.Millisecond); e != nil {
				return r, e
			}
			continue
		}
		if method != "GET" || s.Target.Family() == "meta" || s.retried || r.status == 429 || retryAfter || s.Requests >= s.budget {
			return r, errTransient
		}
		s.retried = true
		if e = s.wait(s.ctx, 2*time.Second); e != nil {
			return r, e
		}
	}
}

func (s *scan) run(fn adapter, restart, partial bool) {
	s.Invoked = true
	for {
		err := fn(s)
		if s.providerHeld && (err == nil || err == errMutation) {
			err = errTransient
		}
		if err == errMutation && restart && s.Restarts == 0 {
			s.Restarts++
			s.Jobs = nil
			s.Inventory = nil
			s.Failures = nil
			s.Evidence = Evidence{PagesRequested: s.PagesRequested, PagesCompleted: s.PagesCompleted}
			continue
		}
		if err == errTransient && (partial || s.providerHeld) && len(s.Jobs) > 0 && s.validated() {
			s.ErrorType = "request_error"
			s.finalize(errUnproven)
			s.Health = temporary
			s.Stop = "request_failure"
			if s.providerHeld {
				s.Stop, s.ErrorType = "rate_limited", "rate_limited"
			}
		} else {
			s.finalize(err)
		}
		return
	}
}

// JSON helpers preserve integer IDs and distinguish absent arrays from empty collections.
func str(v any) string {
	switch a := v.(type) {
	case string:
		return strings.TrimSpace(a)
	case json.Number:
		return a.String()
	case int:
		return strconv.Itoa(a)
	case float64:
		return strconv.FormatFloat(a, 'f', -1, 64)
	}
	return ""
}
func obj(v any) Object  { m, _ := v.(Object); return m }
func array(v any) []any { a, _ := v.([]any); return a }
func at(v any, path string) any {
	for _, k := range strings.Split(path, ".") {
		if a, ok := v.([]any); ok {
			i, e := strconv.Atoi(k)
			if e != nil || i < 0 || i >= len(a) {
				return nil
			}
			v = a[i]
		} else {
			v = obj(v)[k]
		}
	}
	return v
}
func field(m any, keys ...string) string {
	for _, k := range keys {
		if k != "" {
			if s := str(at(m, k)); s != "" {
				return s
			}
		}
	}
	return ""
}
func integer(v any) int {
	switch a := v.(type) {
	case int:
		return a
	case json.Number:
		n, e := strconv.Atoi(a.String())
		if e == nil {
			return n
		}
	case float64:
		if a == float64(int(a)) {
			return int(a)
		}
	}
	return -1
}
func number(v any) int {
	n, e := strconv.Atoi(str(v))
	if e != nil {
		return -1
	}
	return n
}
func labels(v any, k string) []string {
	var names []string
	for _, row := range array(v) {
		if k == "" {
			names = append(names, str(row))
		} else {
			names = append(names, field(row, k))
		}
	}
	return unique(names...)
}
func absolute(base, ref string) string {
	u, e := url.Parse(base)
	if e != nil || ref == "" {
		return ""
	}
	x, e := u.Parse(ref)
	if e != nil {
		return ""
	}
	return x.String()
}
func allowed(raw string, hosts ...string) bool {
	if !HTTPS(raw) {
		return false
	}
	h := host(raw)
	for _, item := range hosts {
		if strings.EqualFold(h, item) {
			return true
		}
	}
	return false
}
func (t Target) apply(raw string, fallback ...string) bool {
	if len(t.AllowedApplyHosts) > 0 {
		return allowed(raw, t.AllowedApplyHosts...)
	}
	return allowed(raw, fallback...)
}
func atomicCheck(m Object, n int) error {
	for _, k := range []string{"", "meta", "pagination"} {
		part := m
		if k != "" {
			if _, ok := m[k]; !ok {
				continue
			}
			part = obj(m[k])
			if part == nil {
				return errSchema
			}
		}
		for _, key := range []string{"total", "total_count", "totalCount"} {
			if v, ok := part[key]; ok && integer(v) != n {
				return errConflict
			}
		}
		for _, key := range []string{"has_more", "hasMore", "hasNextPage", "has_next_page"} {
			if v, ok := part[key]; ok && v != false {
				return errConflict
			}
		}
		for _, key := range []string{"next", "next_url", "next_cursor", "next_page", "nextPage", "nextCursor", "nextUrl"} {
			if v := part[key]; v != nil && v != "" && v != false {
				return errConflict
			}
		}
	}
	return nil
}
