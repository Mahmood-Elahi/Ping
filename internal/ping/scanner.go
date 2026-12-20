package ping

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type scanner struct {
	review       *Worker
	targets      []Target
	workers      int
	keywords     string
	locations    []string
	student      bool
	profile      *Profile
	brands       []brandMapping
	maxMatches   int
	now          time.Time
	states       map[string]Health
	identityGate bool
	adaptive     *admissionProfile
	deadline     time.Time
	receipts     *receipts
	transport    http.RoundTripper
	browser      browserTransport
	clock        func() time.Time
	wait         func(context.Context, time.Duration) error
	observe      func(int, Result)
}

type collection struct {
	*scanner
	throttle  *throttle
	boardHold atomic.Bool
	results   []Result
}

func (cfg scanner) run(ctx context.Context) (report, error) {
	if cfg.workers < 1 {
		return report{}, fmt.Errorf("max workers must be positive")
	}
	if cfg.clock == nil {
		cfg.clock = time.Now
	}
	if cfg.wait == nil {
		cfg.wait = delay
	}
	if cfg.now.IsZero() {
		cfg.now = cfg.clock().UTC()
	}
	if cfg.review == nil {
		cfg.review = reviewer()
		defer cfg.review.Close()
	}
	if cfg.browser == nil {
		worker := &Worker{}
		defer worker.Close()
		cfg.browser = worker
	}
	if cfg.transport == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.MaxIdleConns = cfg.workers * 2
		transport.MaxIdleConnsPerHost = cfg.workers
		defer transport.CloseIdleConnections()
		cfg.transport = transport
	}
	c := collection{scanner: &cfg, throttle: newThrottle(), results: make([]Result, len(cfg.targets))}
	order := plan(c.targets, c.states, c.now, c.identityGate, c.adaptive != nil)
	scopes := map[string]bool{}
	for i, t := range c.targets {
		if scopes[t.ScopeKey()] {
			return report{}, fmt.Errorf("duplicate target scope %q", t.ScopeKey())
		}
		scopes[t.ScopeKey()] = true
		h, ok := c.states[t.HealthKey()]
		c.receipts.cooldown(i, h, ok)
		if t.Family() == "workday" && h.active(c.now) && h.Until.After(c.throttle.holds[t.wdHost()]) {
			c.throttle.holds[t.wdHost()] = *h.Until
		}
	}
	c.receipts.plan(order, c.targets, c.states, c.adaptive != nil)
	// Each index has one writer. Commit results in registry order regardless
	// of provider latency. A dedicated serial consumer owns the browser.
	var observers sync.Mutex
	finish := func(i int, r Result) {
		c.results[i] = r
		c.receipts.terminal(i, r)
		if c.observe != nil {
			observers.Lock()
			defer observers.Unlock()
			// A reporting failure must not change lifecycle evidence.
			defer func() { _ = recover() }()
			c.observe(i, r)
		}
	}
	scanOne := func(i int) { finish(i, c.one(ctx, i, nil)) }
	workday := func() {
		if c.adaptive != nil {
			c.runAdaptive(ctx, order.workday, finish)
			return
		}
		for _, i := range order.workday {
			scanOne(i)
		}
	}
	if c.workers == 1 {
		workday()
		for i, t := range c.targets {
			if order.deferReason[i] != "" || t.Family() == "workday" && len(order.workday) > 0 {
				continue
			}
			scanOne(i)
		}
	} else {
		tasks := make(chan int, len(order.other)+1)
		if len(order.workday) > 0 {
			tasks <- -1
		}
		for _, i := range order.other {
			tasks <- i
		}
		close(tasks)
		var wg sync.WaitGroup
		count := min(len(tasks), c.workers)
		for range count {
			wg.Go(func() {
				for i := range tasks {
					if i < 0 {
						workday()
					} else {
						scanOne(i)
					}
				}
			})
		}
		for _, i := range order.browser {
			scanOne(i)
		}
		wg.Wait()
	}
	for _, i := range slices.Sorted(maps.Keys(order.deferReason)) {
		finish(i, skipped(c.targets[i], order.deferReason[i]))
	}
	for _, r := range c.results {
		if r.reviewErr != nil {
			return report{}, r.reviewErr
		}
		if r.Status == "" {
			return report{}, fmt.Errorf("source result lost")
		}
	}
	r := report{Results: c.results}
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	if err := r.mapBrands(ctx, c.review, c.brands); err != nil {
		return report{}, err
	}
	return r, nil
}

func skipped(t Target, reason string) Result {
	return Result{Target: t, Status: "cooldown_skipped", State: "incomplete", Health: "cooldown_skipped", Reason: reason,
		Mode: "full_authoritative", Authority: "incomplete", Exclusions: map[string]int{}, ErrorType: reason, Hydrated: true, Evidence: Evidence{Stop: reason}}
}

func (c *collection) one(ctx context.Context, index int, lane *admission) (out Result) {
	t := c.targets[index]
	if ctx.Err() != nil {
		return skipped(t, "cancelled")
	}
	if c.states[t.HealthKey()].active(c.now) {
		return skipped(t, "cooldown_active")
	}
	if t.Family() == "greenhouse" && c.boardHold.Load() {
		return skipped(t, errPause.Error())
	}
	s := newScan(ctx, t, c.transport, c.throttle)
	s.review = c.review
	s.wait, s.clock, s.browser = c.wait, c.clock, c.browser
	if t.Family() == "greenhouse" {
		s.boardHold = &c.boardHold
	}
	s.lane = lane
	s.emit = func(kind string, v Object) {
		c.receipts.request(index, kind, v)
		if lane != nil && kind == "workday_post" {
			lane.latency = append(lane.latency, time.Duration(v["latency_seconds"].(float64)*float64(time.Second)))
			if integer(v["status"]) == 429 {
				lane.rejections++
			}
		}
	}
	defer func() {
		if recover() != nil {
			s.Jobs = nil
			s.Matches = nil
			s.Inventory = nil
			s.Failures = nil
			s.finalize(errSchema)
			s.ErrorType = "adapter_error"
			out = *s.Result
		}
	}()
	fn := adapters[t.Family()]
	if contains(t.Platform, "manual", "manual_review") || fn == nil {
		r := skipped(t, "not_started")
		r.State, r.Status, r.Health, r.Reason = "failed", "not_implemented", "source_unreachable", "not_established"
		if contains(t.Platform, "manual", "manual_review") {
			r.Status, r.Health = "manual_review_required", unproven
		}
		r.ErrorType = r.Status
		return r
	}
	if t.SourceActivation == "quarantined" || t.Check() != nil {
		s.finalize(errIdentity)
		return *s.Result
	}
	c.receipts.event("invoke", index, Object{"metered": true})
	s.collect(fn)
	if lane != nil {
		if !c.clock().Before(lane.deadline) {
			s.laneStop = "workday_lane_deadline"
		}
		if s.laneStop != "" {
			r := skipped(t, s.laneStop)
			r.Invoked, r.Posts, r.Requests = s.Invoked, s.Posts, s.Requests
			r.PagesRequested, r.PagesCompleted = s.PagesRequested, s.PagesCompleted
			r.PostResponses, r.PostFailures, r.Post429, r.PostErrors = s.PostResponses, s.PostFailures, s.Post429, s.PostErrors
			r.RetryAt = s.RetryAt
			return r
		}
	}
	if s.Stop == errPause.Error() || s.Stop == errHold.Error() {
		s.Status, s.ErrorType = "cooldown_skipped", s.Stop
		if s.Stop == errPause.Error() {
			s.Health = "cooldown_skipped"
		}
	}
	if s.State == "failed" && s.Health == temporary {
		switch s.HTTPStatus {
		case 429:
			s.ErrorType = "rate_limited"
		case 0:
			s.ErrorType = "request_error"
		default:
			s.ErrorType = "transient_upstream_http"
		}
	}
	if s.reviewErr == nil && (s.State != "failed" && s.Status != "cooldown_skipped" || c.student && len(s.Jobs) > 0) {
		if err := c.filter(ctx, s.Result); err != nil {
			s.reviewErr = err
			s.Matches = nil
			s.finalize(errSchema)
		}
	}
	s.OriginalURL = first(t.EndpointURL, t.SearchURL, t.ListingURL, t.CareersURL)
	return *s.Result
}

func (c *scanner) filter(ctx context.Context, r *Result) error {
	diagnosticsOnly := r.State == "failed" || r.Status == "cooldown_skipped"
	// IBM's full-text search proves a mention, never job ownership.
	if !diagnosticsOnly && r.Target.Family() == "ibm_search" {
		r.Jobs, r.Matches, r.Inventory = nil, nil, nil
		r.Status, r.Usable, r.Authority = "fetched_no_matching_roles", false, "incomplete"
		r.Complete, r.InventoryComplete = false, false
		r.State = "incomplete"
		return nil
	}
	if !diagnosticsOnly {
		r.Matches = nil
		for i := range r.Jobs {
			r.Jobs[i].annotateBrands(c.brands)
		}
	}
	args := Object{"student": c.student, "profile": c.profile, "keywords": c.keywords, "locations": c.locations}
	summaries, err := c.review.batches(ctx, "filter", args, len(r.Jobs), func(i int) any {
		j := r.Jobs[i]
		row := Object{"job": c.profile.reviewJob(j, false)}
		if c.student {
			row["sections"] = educationSections(j)
		}
		return row
	}, func(i int, v any) error {
		if diagnosticsOnly {
			return nil
		}
		j := &r.Jobs[i]
		decision := obj(v)
		reason, ok := decision["reason"].(string)
		if !ok || !contains(reason, "", "keyword", "location", "job_type", "eligibility", "seniority", "new_grad", "graduate_only", "defense") {
			return errProtocol
		}
		if c.student && contains(reason, "", "location", "defense", "graduate_only") {
			if err := j.annotateEducation(obj(decision["annotation"])); err != nil {
				return err
			}
		}
		if reason != "" {
			r.Exclusions[reason]++
		} else {
			r.Matches = append(r.Matches, *j)
		}
		return nil
	})
	r.summaries = summaries
	if err != nil || diagnosticsOnly {
		return err
	}
	if n := c.maxMatches; n > 0 && len(r.Matches) > n {
		r.Exclusions["limit"] = len(r.Matches) - n
		r.Matches = r.Matches[:n]
		r.finalize(errLimit)
		r.Stop, r.Reason = "post_filter_safety_limit_reached", "post_filter_safety_limit_reached"
	}
	if len(r.Matches) > 0 {
		r.Status = "fetched"
	} else {
		r.Status = "fetched_no_matching_roles"
	}
	return nil
}

func (c *collection) runAdaptive(ctx context.Context, indices []int, finish func(int, Result)) {
	now := c.clock()
	end := now.Add(1200 * time.Second)
	if !c.deadline.IsZero() && c.deadline.Before(end) {
		end = c.deadline
	}
	lane := admission{admissionProfile: *c.adaptive, deadline: end}
	ctx, cancel := context.WithTimeout(ctx, end.Sub(now))
	defer cancel()
	queue := lane.reserve(lane.candidates(indices, c.targets, c.states, c.now), c.throttle, now)
	var later []candidate
	for pos, x := range queue {
		c.receipts.decision(x.index, x.tier, pos+1, c.states[x.key].Until)
	}
	for len(queue) > 0 {
		x := queue[0]
		queue = queue[1:]
		t := c.targets[x.index]
		pause, reason := lane.start(x, c.throttle, c.clock(), c.states[x.key].active(c.now))
		if ctx.Err() != nil {
			reason = "workday_lane_deadline"
		}
		if pause > 0 && reason == "" && c.wait(ctx, pause) != nil {
			reason = "workday_lane_deadline"
		}
		var result Result
		if reason == "" {
			result = c.one(ctx, x.index, &lane)
		} else {
			result = skipped(t, reason)
			if until := c.throttle.holds[x.host]; until.After(c.clock()) {
				result.RetryAt = &until
			}
		}
		if result.Posts == 0 && lane.reserved != nil && x.tier == "warm" &&
			contains(result.Stop, "workday_lane_recovery_reserve", "workday_lane_board_post_estimate", "workday_lane_board_time_estimate") {
			later = append(later, x)
			continue
		}
		finish(x.index, result)
		if lane.reserved != nil && lane.reserved.index == x.index {
			lane.reserved = nil
			queue = slices.Concat(later, queue)
			later = nil
		}
	}
}
