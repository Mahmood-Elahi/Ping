package ping

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fakeBoard(name string) Target {
	t := Target{Name: name, Slug: fold(name), Platform: "greenhouse"}
	t.defaults(false)
	return t
}
func TestOrchestration(t *testing.T) {
	now := parseTime("2026-12-01T00:00:00Z")
	targets := []Target{fakeBoard("First"), fakeBoard("Second"), fakeBoard("Held"), fakeBoard("Broken"), fakeBoard("Capped"), fakeBoard("Search")}
	targets[5].InventoryAuthority = "discovery_only"
	targets = append(targets, Target{Name: "Manual", Platform: "manual_review", SourceActivation: "quarantined", SourceScope: "default"})
	path := filepath.Join(t.TempDir(), "receipts")
	receipts, err := startReceipts(path, targets, false)
	if err != nil {
		t.Fatal(err)
	}
	count := atomic.Int32{}
	release := make(chan struct{})
	sc := scanner{targets: targets, workers: 3, now: now, student: true, maxMatches: 1, receipts: receipts, states: map[string]Health{targets[2].HealthKey(): {Until: ptr(now.Add(time.Hour))}},
		observe: func(i int, r Result) {
			count.Add(1)
			if i == 1 {
				close(release)
			}
			if i == 3 {
				panic("bad reporter")
			}
		},
		transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "boards-api.greenhouse.io" {
				return nil, fmt.Errorf("unexpected mock request")
			}
			slug := strings.Split(r.URL.Path, "/")[3]
			switch slug {
			case "first":
				select {
				case <-release:
				case <-time.After(2 * time.Second):
					return reply(r, 400, ""), nil
				}
			case "broken":
				panic("bad adapter")
			case "held":
				t.Error("dispatch during cooldown")
			}
			rows := []Object{}
			for i := 1; i <= 2; i++ {
				title := "Software Intern"
				if i == 2 && slug != "capped" {
					title = "Senior Software Engineer"
				}
				rows = append(rows, Object{"title": title, "id": i, "location": Object{"name": "Toronto, Canada"}, "content": "A synthetic posting", "absolute_url": fmt.Sprintf("https://boards.greenhouse.io/%s/jobs/%d", slug, i)})
			}
			return reply(r, 200, compact(Object{"jobs": rows})), nil
		})}
	report, err := sc.run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := receipts.close(); err != nil {
		t.Fatal(err)
	}
	if count.Load() != int32(len(targets)) {
		t.Fatal("observer lost result")
	}
	for i, r := range report.Results {
		if r.Target.Name != targets[i].Name || r.Authoritative() != (i < 2) {
			t.Errorf("%d %+v", i, r.coverage())
		}
	}
	if len(report.jobs(false)) != 8 || len(report.jobs(true)) != 4 || report.Results[4].Exclusions["limit"] != 1 || report.Results[5].Health != discovery || len(report.evidence().protected) != 4 {
		t.Fatal(report.healthSummary())
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "Toronto") || strings.Contains(string(body), "First") || strings.Contains(string(body), "greenhouse") {
		t.Error("public receipt contains source or job data")
	}
	terminal, dispatch := 0, 0
	for i, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
		var m Object
		if json.Unmarshal([]byte(line), &m) != nil || integer(m["seq"]) != i+1 {
			t.Fatal("torn receipt")
		}
		switch m["event"] {
		case "terminal":
			terminal++
		case "dispatch":
			dispatch++
		}
	}
	if terminal != len(targets) || dispatch != 5 {
		t.Fatalf("terminal %d dispatch %d", terminal, dispatch)
	}
}
func TestProviderBackpressure(t *testing.T) {
	calls := 0
	sc := scanner{targets: []Target{fakeBoard("a"), fakeBoard("b")}, workers: 1, transport: roundTrip(func(r *http.Request) (*http.Response, error) { calls++; return reply(r, 429, ""), nil })}
	got, err := sc.run(t.Context())
	if err != nil || calls != 1 || got.Results[1].Stop != "rate_limit_backpressure" || got.Results[1].Invoked {
		t.Fatal(calls, got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got, err = sc.run(ctx)
	if err == nil || calls != 1 || len(got.Results) != 2 {
		t.Fatal("lost cancellation")
	}
}

func TestParentMappings(t *testing.T) {
	mappings, err := loadBrands("../../config/company_parent_source_mappings.yaml")
	if err != nil || len(mappings) != 5 {
		t.Fatal(mappings, err)
	}
	j := Job{Source: "custom:meta", Company: "Meta", Departments: []string{" Instagram ", "WhatsApp UK"}, Raw: Object{"child_brands": []any{"Forged"}}}
	j.annotateBrands(mappings)
	if !slices.Equal(j.Brands, []string{"Instagram"}) {
		t.Fatal(j)
	}
	j.Company = "Other"
	j.annotateBrands(mappings)
	if len(j.Brands) != 0 || j.Raw["child_brands"] != nil {
		t.Fatal("inherited unrelated brand")
	}
	targets, err := Registry("../../config", true, true)
	if err != nil {
		t.Fatal(err)
	}
	coverage, err := originalCoverage("../../config/company_remaining_inventory_v2.csv", targets, mappings)
	if err != nil || integer(coverage["mapped_child_brands_covered"]) != 4 || integer(coverage["total_original_companies_covered"]) != 209 {
		t.Fatal(coverage, err)
	}
}
func TestRecoveryPlan(t *testing.T) {
	now := parseTime("2026-12-01T00:00:00Z")
	states := map[string]Health{}
	var targets []Target
	base := workdayTarget(t)
	for i := range 21 {
		a := base
		a.Name = fmt.Sprintf("Board%d", i)
		a.WorkdayIdentity = maps.Clone(base.WorkdayIdentity)
		a.WorkdayIdentity["expected_employer_name"] = a.Name
		if i == 19 {
			a.WorkdayIdentity = nil
		}
		targets = append(targets, a)
		h := Health{Until: ptr(now.Add(-time.Hour)), Updated: now.Add(time.Duration(-i) * time.Hour)}
		if i == 0 || i == 20 {
			h.Success = ptr(now.Add(-time.Hour))
		}
		if i == 20 {
			h.Until = nil
		}
		states[a.HealthKey()] = h
	}
	p := plan(targets, states, now, true, false)
	if p.workday[0] != 20 || len(p.admitted) != 16 || p.workday[1] != 18 || p.deferReason[0] != "workday_recovery_deferred" || p.deferReason[19] != "workday_recovery_identity_unavailable" || len(p.deferReason) != 4 {
		t.Fatal(p)
	}
	if p := plan(targets, states, now, false, false); p.workday[1] != 19 || len(p.admitted) != 16 {
		t.Fatal(p)
	}
	path := filepath.Join(t.TempDir(), "profile")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAdmission(path); err == nil {
		t.Error("unapproved profile accepted")
	}
	a := admission{admissionProfile: admissionProfile{Latency: 1, Posts: 10, Probes: 3, Unknown: 2}, deadline: now.Add(2 * time.Minute)}
	order := plan(targets, states, now, false, true)
	th := newThrottle()
	q := a.reserve(a.candidates(order.workday, targets, states, now), th, now)
	if q[0].tier != "warm" || q[len(q)-1].tier != "unverified" || a.reserved == nil {
		t.Fatal(q)
	}
	if n, _ := a.available(q[0]); n != 8 {
		t.Fatal(n)
	}
	a.rejections = 4
	if _, reason := a.start(*a.reserved, th, now, false); reason != "workday_lane_probe_429_stop" {
		t.Fatal(reason)
	}
}

func TestGreenhouseDetailHoldRetainsIndex(t *testing.T) {
	for _, status := range []int{200, 429, 503} {
		calls := 0
		sc := scanner{targets: []Target{fakeBoard("a"), fakeBoard("b")}, workers: 1, transport: roundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return reply(req, 200, `{"jobs":[{"id":"1","title":"Intern","absolute_url":"https://boards.greenhouse.io/a/jobs/1"},{"id":"2","title":"Analyst","absolute_url":"https://boards.greenhouse.io/a/jobs/2"}]}`), nil
			}
			r := reply(req, status, "{}")
			if status != 429 {
				r.Header.Set("Retry-After", "60")
			}
			return r, nil
		})}
		got, err := sc.run(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		first, second := got.Results[0], got.Results[1]
		if calls != 2 || first.Authoritative() || len(first.Inventory) != 2 || first.Stop != "rate_limited" || second.Invoked || second.Stop != "rate_limit_backpressure" {
			t.Fatal(status, calls, len(first.Inventory), first.Stop, second.Stop)
		}
	}
}
