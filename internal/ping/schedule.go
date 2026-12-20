package ping

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"time"
)

const recoveryLimit = 16
const scanInterval = 6 * time.Hour
const dashboardDeadline = 40 * time.Minute

type schedule struct {
	workday, other, browser []int
	deferReason             map[int]string
	admitted                map[int]bool
}

func (t Target) authoritativeWorkdayBinding() bool {
	_, err := t.workdaySites()
	return err == nil && len(t.WorkdayIdentity) > 0 && t.SourceActivation == "active" && t.InventoryAuthority == "authoritative"
}

func plan(targets []Target, states map[string]Health, now time.Time, gate bool, adaptive bool) schedule {
	order := schedule{deferReason: map[int]string{}, admitted: map[int]bool{}}
	type expired struct {
		index       int
		observation time.Time
		success     *time.Time
	}
	var healthy, ordinary []int
	var recovery []expired
	for i, t := range targets {
		if t.Family() != "workday" {
			continue
		}
		h := states[t.HealthKey()]
		if h.Until != nil && !h.active(now) {
			when := h.Updated
			if when.IsZero() {
				when = *h.Until
			}
			recovery = append(recovery, expired{i, when, h.Success})
		} else if h.Success != nil {
			healthy = append(healthy, i)
		} else {
			ordinary = append(ordinary, i)
		}
	}
	staged := adaptive || len(recovery) > 0
	if !adaptive && staged {
		slices.SortStableFunc(recovery, func(a, b expired) int {
			if n := a.observation.Compare(b.observation); n != 0 {
				return n
			}
			return boolCompare(a.success == nil, b.success == nil)
		})
		var eligible, proven []int
		for _, item := range recovery {
			i := item.index
			if gate && !targets[i].authoritativeWorkdayBinding() {
				order.deferReason[i] = "workday_recovery_identity_unavailable"
				continue
			}
			eligible = append(eligible, i)
			if gate && item.success != nil && !item.success.After(now) {
				proven = append(proven, i)
			}
		}
		if len(proven) > 0 {
			slices.Sort(proven)
			head := proven[rotation(now, 1, len(proven))]
			i := slices.Index(eligible, head)
			copy(eligible[1:], eligible[:i])
			eligible[0] = head
		}
		for i, index := range eligible {
			if i < recoveryLimit {
				order.admitted[index] = true
			} else {
				order.deferReason[index] = "workday_recovery_deferred"
			}
		}
		order.workday = slices.Concat(healthy, eligible[:min(recoveryLimit, len(eligible))], ordinary)
	}
	for i, t := range targets {
		if t.Family() == "workday" && staged {
			if adaptive {
				order.workday = append(order.workday, i)
			}
		} else if t.Family() == "browser_rendered_html" {
			order.browser = append(order.browser, i)
		} else {
			order.other = append(order.other, i)
		}
	}
	return order
}
func boolCompare(a, b bool) int {
	if a == b {
		return 0
	}
	if a {
		return 1
	}
	return -1
}
func rotation(now time.Time, stride, n int) int {
	return (int(now.Unix()/int64(scanInterval/time.Second))*stride%n + n) % n
}

// Approval is bound to the exact reviewed file. The tagged deployment
// contains no approved adaptive profile or post-pause trial board.
var approvedProfiles = map[string]bool{}

type admissionProfile struct {
	Latency float64        `json:"p90_post_seconds"`
	Costs   map[string]int `json:"expected_posts"`
	Floors  map[string]int `json:"historical_post_floors"`
	Unknown int            `json:"unknown_board_posts"`
	Posts   int            `json:"lane_posts"`
	Probes  int            `json:"probe_posts"`
	Runs    []int64        `json:"reviewed_scheduled_run_ids"`
}

func loadAdmission(path string) (*admissionProfile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !approvedProfiles[digest(string(raw))] {
		return nil, fmt.Errorf("the Workday admission profile has no release approval")
	}
	var p admissionProfile
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return nil, err
	}
	if p.Latency <= 0 || p.Latency > 1200 || p.Posts < 1 || p.Posts > 1000 || p.Probes < 1 || p.Probes > min(200, p.Posts) || p.Unknown < 1 || p.Unknown > 1000 || p.Costs == nil {
		return nil, fmt.Errorf("invalid Workday admission ceilings")
	}
	for _, costs := range []map[string]int{p.Costs, p.Floors} {
		for k, v := range costs {
			if !strings.HasPrefix(k, "workday:") || v < 1 || v > 1000 {
				return nil, fmt.Errorf("invalid Workday cost evidence")
			}
		}
	}
	slices.Sort(p.Runs)
	if len(slices.Compact(p.Runs)) < 2 || p.Runs[0] < 1 {
		return nil, fmt.Errorf("two reviewed runs required")
	}
	return &p, nil
}

type candidate struct {
	index, rank, cost int
	key, host, tier   string
	success           *time.Time
	measured          bool
}

func (p admissionProfile) candidates(indices []int, targets []Target, states map[string]Health, now time.Time) []candidate {
	list := make([]candidate, 0, len(indices))
	for _, i := range indices {
		t := targets[i]
		key := t.HealthKey()
		cost, known := p.Costs[key]
		if !known {
			cost = p.Unknown
		}
		c := candidate{i, 0, max(cost, p.Floors[key]), key, t.wdHost(), "recovery", states[key].Success, known || p.Floors[key] > 0}
		if !t.authoritativeWorkdayBinding() {
			c.tier = "unverified"
		} else if c.success != nil && c.success.After(now.Add(-24*time.Hour)) && !c.success.After(now) {
			c.tier = "warm"
		}
		list = append(list, c)
	}
	if len(list) == 0 {
		return list
	}
	slices.SortFunc(list, func(a, b candidate) int { return strings.Compare(a.key, b.key) })
	stride := max(1, len(list)/2)
	for gcd(stride, len(list)) != 1 {
		stride++
	}
	off := rotation(now, stride, len(list))
	var warm, recovery, other []candidate
	for i, c := range slices.Concat(list[off:], list[:off]) {
		c.rank = i
		switch c.tier {
		case "warm":
			warm = append(warm, c)
		case "recovery":
			recovery = append(recovery, c)
		default:
			other = append(other, c)
		}
	}
	slices.SortStableFunc(warm, func(a, b candidate) int { return cmp.Or(b.success.Compare(*a.success), cmp.Compare(a.cost, b.cost)) })
	if len(recovery) > 1 {
		slices.SortStableFunc(recovery[1:], costOrder)
	}
	return slices.Concat(warm, recovery, other)
}
func costOrder(a, b candidate) int {
	return cmp.Or(boolCompare(a.tier == "unverified", b.tier == "unverified"), boolCompare(!a.measured, !b.measured), cmp.Compare(a.cost, b.cost), cmp.Compare(a.rank, b.rank))
}
func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

type admission struct {
	admissionProfile
	deadline                  time.Time
	posts, probes, rejections int
	paused                    time.Duration
	latency                   []time.Duration
	reserved                  *candidate
	early                     bool
}

func (a *admission) reserve(list []candidate, th *throttle, now time.Time) []candidate {
	var warm, rest []candidate
	seconds := max(1, a.Latency)
	total, large, known := 0, false, true
	for _, c := range list {
		if c.tier == "warm" {
			total += c.cost
			large = large || 2*c.cost > a.Posts
			known = known && a.Costs[c.key] > 0
			warm = append(warm, c)
			continue
		}
		rest = append(rest, c)
		if c.tier == "recovery" && c.cost <= min(a.Probes, a.Posts/2) && float64(c.cost)*seconds < a.deadline.Sub(now).Seconds() && !th.holds[c.host].After(now) && (a.reserved == nil || c.rank < a.reserved.rank) {
			a.reserved = &c
		}
	}
	if a.reserved == nil {
		return list
	}
	r := *a.reserved
	rest = slices.DeleteFunc(rest, func(c candidate) bool { return c.index == r.index })
	slices.SortStableFunc(rest, costOrder)
	a.early = large && known && a.Costs[r.key] > 0 && total+r.cost <= a.Posts && float64(total+r.cost)*seconds < a.deadline.Sub(now).Seconds()
	if a.early {
		return slices.Concat([]candidate{r}, warm, rest)
	}
	return slices.Concat(warm, []candidate{r}, rest)
}
func (a *admission) available(c candidate) (int, time.Duration) {
	posts := a.Posts - a.posts
	reserve := time.Duration(0)
	if c.tier == "warm" {
		if a.reserved != nil {
			posts -= a.reserved.cost
			reserve = time.Duration(float64(a.reserved.cost) * max(1, a.Latency) * 1e9)
		}
	} else {
		budget := a.Probes
		if a.early && a.reserved != nil {
			budget = a.reserved.cost
		}
		posts = min(posts, budget-a.probes)
	}
	return posts, reserve
}
func (a *admission) start(c candidate, th *throttle, now time.Time) (time.Duration, string) {
	available, reserve := a.available(c)
	left := a.deadline.Sub(now)
	switch {
	case left <= 0:
		return 0, "workday_lane_deadline"
	case a.posts >= a.Posts:
		return 0, "workday_lane_post_budget"
	case c.tier == "warm" && (available <= 0 || left <= reserve):
		return 0, "workday_lane_recovery_reserve"
	case available <= 0:
		return 0, "workday_lane_probe_budget"
	case th.holds[c.host].After(now):
		return 0, "workday_lane_host_cooldown"
	case c.tier == "unverified":
		return 0, "workday_lane_unverified_identity"
	case c.tier != "warm" && a.rejections >= 4:
		return 0, "workday_lane_probe_429_stop"
	}
	pause := max(0, th.paused.Sub(now))
	if a.paused+pause > 2*time.Minute {
		return 0, "workday_lane_pause_budget"
	}
	if c.cost > available {
		return 0, "workday_lane_board_post_estimate"
	}
	delay := time.Duration(a.Latency * 1e9)
	if n := len(a.latency); n > 0 {
		slices.Sort(a.latency)
		delay = max(delay, a.latency[(9*n-1)/10])
	}
	ready := max(pause, th.next.Sub(now))
	slow := max(delay, 3*time.Second)
	count := min(c.cost, max(0, int(math.Ceil(float64(th.paced.Sub(now)-ready)/float64(slow)))))
	span := ready + time.Duration(count)*slow + time.Duration(c.cost-count)*max(time.Second, delay)
	if span >= left-reserve {
		return 0, "workday_lane_board_time_estimate"
	}
	a.paused += pause
	return pause, ""
}
