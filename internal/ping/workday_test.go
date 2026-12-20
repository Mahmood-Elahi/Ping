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

func TestWorkdayMeasuredCostAndReservation(t *testing.T) {
	target := workdayTarget(t)
	key := target.HealthKey()
	a := admission{admissionProfile: admissionProfile{Costs: map[string]int{key: 1}, Floors: map[string]int{key: 8}, Unknown: 3, Posts: 10, Probes: 3, Latency: 1}, deadline: testNow.Add(time.Minute)}
	cost := func() int { return a.candidates([]int{0}, []Target{target}, nil, testNow)[0].cost }
	if cost() != 1 {
		t.Fatal("measured cost overridden")
	}
	delete(a.Costs, key)
	if cost() != 8 {
		t.Fatal("historical floor ignored")
	}
	a.Floors[key] = 2
	if cost() != 3 {
		t.Fatal("fallback ignored")
	}
	warm := candidate{index: 0, key: "warm", host: "warm", tier: "warm", cost: 7}
	probe := candidate{index: 1, key: "probe", host: "probe", tier: "recovery", cost: 1}
	a.Costs = map[string]int{"warm": 7, "probe": 1}
	th := newThrottle()
	queue := a.reserve([]candidate{warm, probe}, th, testNow)
	if queue[0] != warm || a.reserved == nil || *a.reserved != probe {
		t.Fatal(queue)
	}
	if n, _ := a.available(probe); n != 3 {
		t.Fatal(n)
	}
	th.signal(probe.host, 429, "600", testNow)
	until := th.signal(probe.host, 503, "15", testNow)
	if until == nil || !until.Equal(testNow.Add(10*time.Minute)) {
		t.Fatal(until)
	}
	if _, reason := a.start(probe, th, testNow, false); reason != "workday_lane_host_cooldown" {
		t.Fatal(reason)
	}
	if _, reason := a.start(probe, th, testNow, true); reason != "cooldown_active" {
		t.Fatal(reason)
	}
}

func TestWorkdayPhysicalLaneBudget(t *testing.T) {
	for _, want := range []string{"workday_lane_post_budget", "workday_lane_probe_budget", "workday_lane_recovery_reserve", "workday_lane_deadline"} {
		target := workdayTarget(t)
		now := testNow
		lane := admission{admissionProfile: admissionProfile{Latency: 1, Posts: 3, Probes: 2}, deadline: now.Add(time.Minute)}
		lane.current = candidate{tier: "warm", cost: 1}
		switch want {
		case "workday_lane_post_budget":
			lane.Posts = 2
		case "workday_lane_probe_budget":
			lane.current.tier = "recovery"
		case "workday_lane_recovery_reserve":
			lane.reserved = &candidate{cost: 1}
		case "workday_lane_deadline":
			lane.deadline = now.Add(2 * time.Second)
		}
		calls := 0
		rt := roundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			var rows []Object
			for i := range 20 {
				rows = append(rows, Object{"title": "Engineer", "externalPath": fmt.Sprintf("/job/Canada/Engineer_R%d", 100000+calls*20+i)})
			}
			n := 2000
			vals := []Object{{"id": "CA", "count": 1000}, {"id": "US", "count": 1000}}
			if calls > 1 {
				n = 1000
				vals = vals[:1]
			}
			return reply(req, 200, compact(Object{"total": n, "jobPostings": rows, "facets": []Object{{"facetParameter": "country", "values": vals}}})), nil
		})
		c := collection{scanner: &scanner{targets: []Target{target}, transport: rt}, throttle: newThrottle()}
		c.clock = func() time.Time { return now }
		c.wait = func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil }
		s := c.one(t.Context(), 0, &lane)
		if calls != 2 || s.Posts != calls || lane.posts != calls || s.Stop != want || s.PostResponses != calls || s.Status != "cooldown_skipped" || len(s.Inventory) != 0 || s.Authoritative() {
			t.Fatal(want, calls, s.Stop, s.Health)
		}
	}
}
