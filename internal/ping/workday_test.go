package ping

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func workdayTarget(t *testing.T) Target {
	for _, c := range examples[providerCase](t, "providers") {
		if c.Target.Platform == "workday" && c.Outcome == "positive" {
			a := c.Target
			a.defaults(false)
			return a
		}
	}
	t.Fatal("missing workday case")
	return Target{}
}
func TestWorkdayPartitions(t *testing.T) {
	for _, mutation := range []int{0, 1, 2} {
		target := workdayTarget(t)
		roots := 0
		calls := 0
		rt := roundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			var body struct {
				AppliedFacets facets
				Offset        int
			}
			if e := json.NewDecoder(req.Body).Decode(&body); e != nil {
				t.Fatal(e)
			}
			vs := body.AppliedFacets["country"]
			n, base := 2000, 0
			vals := []Object{{"id": "CA", "count": 1000}, {"id": "US", "count": 1000}}
			if len(vs) == 0 {
				roots++
				if roots%2 == 0 && roots <= mutation*2 {
					base = 1
				}
			} else {
				n = 1000
				if vs[0] == "US" {
					base = 1000
				}
			}
			var rows []Object
			for i := range 20 {
				k := 100000 + base + body.Offset + i
				rows = append(rows, Object{"title": "Engineer", "externalPath": fmt.Sprintf("/job/Canada/Engineer_R%d", k)})
			}
			return reply(req, 200, compact(Object{"total": n, "jobPostings": rows, "facets": []Object{{"facetParameter": "country", "values": vals}}})), nil
		})
		s := newScan(t.Context(), target, rt, nil)
		now := time.Now()
		s.clock = func() time.Time { return now }
		s.wait = func(ctx context.Context, d time.Duration) error { now = now.Add(d); return ctx.Err() }
		s.collect(workday)
		if calls != 102*(1+min(1, mutation)) || s.Posts != calls || s.Authoritative() != (mutation < 2) || len(s.Jobs) != 2000 || s.Restarts != min(1, mutation) {
			t.Fatal(mutation, calls, s.Posts, s.Health, len(s.Jobs), s.Restarts)
		}
	}
}
func TestWorkdayAdmissionAndBudget(t *testing.T) {
	for _, mode := range []string{"identity", "limit", "throttle", "missing", "unbound"} {
		a := workdayTarget(t)
		calls := 0
		switch mode {
		case "identity":
			a.WorkdayIdentity["expected_employer_name"] = "Other"
		case "limit":
			a.WorkdayRequestBudget = 1
		case "unbound":
			a.WorkdayIdentity = nil
		}
		s := newScan(t.Context(), a, roundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			switch mode {
			case "throttle":
				return reply(req, 429, ""), nil
			case "missing":
				return reply(req, 200, `{"jobPostings":[]}`), nil
			case "limit":
				var rows []Object
				for i := range 20 {
					rows = append(rows, Object{"title": "Engineer", "externalPath": fmt.Sprintf("/job/Canada/Engineer_R%d", 100000+i)})
				}
				return reply(req, 200, compact(Object{"total": 21, "jobPostings": rows})), nil
			}
			return reply(req, 200, `{"total":0,"jobPostings":[]}`), nil
		}), nil)
		s.collect(workday)
		if s.Authoritative() || calls > 1 || calls != s.Posts || mode == "identity" && calls != 0 || mode == "limit" && !s.Limited || mode == "throttle" && s.RetryAt == nil {
			t.Fatal(mode, s.Health, calls)
		}
	}
}

func TestPostAccounting(t *testing.T) {
	for _, status := range []int{429, 200, 0} {
		target := workdayTarget(t)
		target.MaxResponseBytes = 1
		s := newScan(t.Context(), target, roundTrip(func(req *http.Request) (*http.Response, error) {
			if status == 0 {
				return nil, fmt.Errorf("private")
			}
			r := reply(req, status, "private")
			r.Header.Set("Retry-After", "120")
			return r, nil
		}), nil)
		s.clock = func() time.Time { return testNow }
		var post Object
		s.emit = func(kind string, m Object) {
			if kind == "workday_post" {
				post = m
			}
		}
		s.collect(workday)
		if s.Posts != 1 || s.PostResponses+s.PostErrors != 1 || post["sequence"] != 1 || s.Authoritative() || status == 429 && (post["retry_after"] != "parsed" || post["cooldown_until"] == nil) {
			t.Fatal(post)
		}
		if f := s.failureReceipt(); f == nil || field(f, "http.stage") != "listing" || field(f, "adapter") != "workday" {
			t.Fatal(f)
		}
	}
}
