package ping

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

type mockRequest struct {
	Method, URL, Body, Final, Error string
	Status                          int
	Params                          Object
	Data                            any
	Headers                         map[string]string
}
type providerCase struct {
	Origin, Outcome, Health string
	Target                  Target
	Requests                []mockRequest
	Jobs                    []Job
	Inventory               []InventoryItem
	Failures                []Failure
	Complete                bool
}

func TestProviders(t *testing.T) {
	covered := map[string]bool{}
	for i, c := range examples[providerCase](t, "providers") {
		a := c.Target
		a.defaults(false)
		a.SourceActivation = first(c.Target.SourceActivation, "active") // Direct adapter fixtures construct an effective target.
		if c.Outcome == "positive" {
			covered[a.Family()] = true
		}
		t.Run(fmt.Sprintf("%s/%s/%03d", a.Family(), c.Outcome, i), func(t *testing.T) {
			t.Log(c.Origin)
			n := 0
			rt := roundTrip(func(r *http.Request) (*http.Response, error) {
				if n >= len(c.Requests) {
					t.Fatalf("unexpected %s %s", r.Method, r.URL)
				}
				op := c.Requests[n]
				n++
				u, e := url.Parse(query(op.URL, op.Params))
				if e != nil {
					t.Fatal(e)
				}
				if !strings.EqualFold(r.Method, op.Method) || r.URL.Scheme != u.Scheme || r.URL.Host != u.Host || r.URL.Path != u.Path || !reflect.DeepEqual(r.URL.Query(), u.Query()) {
					t.Errorf("request %d: %s %s want %s %s", n, r.Method, r.URL, op.Method, u)
				}
				if op.Data != nil && r.Method == "POST" {
					body, _ := io.ReadAll(r.Body)
					var v any
					if json.Unmarshal(body, &v) == nil && compact(v) != compact(op.Data) {
						t.Errorf("body %s want %s", body, compact(op.Data))
					}
				}
				if op.Error == "AdapterError" {
					return reply(r, 422, ""), nil
				}
				if op.Error != "" {
					return nil, fmt.Errorf("mock transport failure")
				}
				resp := reply(r, op.Status, op.Body)
				if op.Final != "" && a.EndpointVariant == "icims_jibe_api" {
					if final, err := url.Parse(op.Final); err == nil && !reflect.DeepEqual(final.Query(), u.Query()) {
						resp.Request = r.Clone(r.Context())
						resp.Request.URL = final
					}
				}
				// Some original doubles use a sentinel for every URL. Replay real
				// cross-host changes as redirects before the body can be trusted.
				if op.Final != "" && op.Final != "https://jobs.test" && host(op.Final) != host(op.URL) && a.Family() != "first_party_json" {
					resp.StatusCode = 302
					resp.Header.Set("Location", op.Final)
				}
				for k, v := range op.Headers {
					resp.Header.Set(k, v)
				}
				return resp, nil
			})
			s := newScan(t.Context(), a, rt, nil)
			if a.Family() == "browser_rendered_html" {
				s.browser = renderedReplay{rt}
			}
			s.wait = instant
			fn := adapters[a.Family()]
			if fn == nil {
				t.Fatal("no dispatch")
			}
			if c.Outcome == "rejected" {
				s.collect(func(s *scan) error {
					err := fn(s)
					if compact(c.Jobs) != compact(s.Jobs) {
						t.Error("pre-finalization extraction differs")
					}
					return err
				})
				if s.Authoritative() || s.Usable || len(s.Jobs) != 0 || s.Health != c.Health {
					t.Errorf("unverified inventory was published: %s", s.Health)
				}
				return
			}
			s.collect(fn)
			if c.Outcome == "invalid" {
				if s.Authoritative() || len(s.Jobs) > 0 {
					t.Errorf("accepted invalid collection %s", s.Health)
				}
				return
			}
			if s.State == "failed" || len(s.Jobs) != len(c.Jobs) || n != len(c.Requests) {
				t.Fatalf("state %s %s got %d jobs, %d requests, want %d jobs, %d requests", s.State, s.Health, len(s.Jobs), n, len(c.Jobs), len(c.Requests))
			}
			if c.Health != "" && c.Health != s.Health {
				t.Errorf("health %s want %s", s.Health, c.Health)
			}
			if len(c.Inventory) > 0 && !reflect.DeepEqual(c.Inventory, s.Inventory) {
				t.Errorf("inventory mismatch %.250s != %.250s", compact(s.Inventory), compact(c.Inventory))
			}
			if c.Outcome == "positive" && c.Complete != s.Authoritative() {
				t.Errorf("authority %t (%s) want %t (%s)", s.Authoritative(), s.Health, c.Complete, c.Health)
			}
			for i, j := range s.Jobs {
				var got, want Object
				json.Unmarshal([]byte(compact(j)), &got)
				json.Unmarshal([]byte(compact(c.Jobs[i])), &want)
				for k, v := range want {
					if !reflect.DeepEqual(got[k], v) {
						t.Errorf("job %d %s: %.900s want %.900s", i, k, compact(got[k]), compact(v))
					}
				}
				if t.Failed() {
					break
				}
			}
		})
	}
	for p := range contracts {
		if !covered[p] {
			t.Error("missing provider fixture", p)
		}
	}
}
