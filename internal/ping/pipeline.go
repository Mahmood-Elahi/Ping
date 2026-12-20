package ping

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

type pipeline struct {
	options
	started                  time.Time
	outputWriter, diagnostic io.Writer
	events                   events
	scan                     scanner
	original                 Object
	timing                   *Timing
	db                       *localJobs
	remote                   *store
	publisher                *sheets
}

func (p *pipeline) configure() error {
	var err error
	c := &p.scan
	c.workers = 6
	c.student = !contains(p.mode, "search", "linkedin")
	c.keywords, c.locations, c.maxMatches = p.keywords, p.locations, p.maxJobs
	c.now = p.asOf
	if c.now.IsZero() {
		c.now = time.Now().UTC().Truncate(time.Microsecond)
	}
	if p.profilePath != "" {
		c.profile, err = LoadProfile(p.profilePath)
		if err != nil {
			return err
		}
	}
	if p.timingPath != "" {
		cfg, err := LoadTiming(p.timingPath)
		if err != nil {
			return err
		}
		p.timing = &cfg
	}
	if p.mode == "retention" || !contains("company_careers", p.scrapers...) {
		return nil
	}
	c.targets, err = Registry(p.dir, true, c.student)
	if err != nil {
		return err
	}
	c.brands, err = loadBrands(filepath.Join(p.dir, "company_parent_source_mappings.yaml"))
	if err != nil {
		return err
	}
	p.original, err = originalCoverage(filepath.Join(p.dir, "company_remaining_inventory_v2.csv"), c.targets, c.brands)
	if err != nil {
		return err
	}
	if p.mode == "dashboard" && !p.audit && !p.dry && p.resume == "" {
		c.identityGate = os.Getenv("PING_WORKDAY_RECOVERY_IDENTITY_GATE") == "true"
		if os.Getenv("PING_WORKDAY_ADAPTIVE_SCHEDULER") == "true" {
			c.adaptive, err = loadAdmission(os.Getenv("PING_WORKDAY_REVIEWED_PROFILE"))
			if err != nil {
				return err
			}
			c.deadline = p.started.Add(dashboardDeadline)
		}
	}
	return nil
}

func (p *pipeline) validate(ctx context.Context) error {
	raw, err := Registry(p.dir, false, false)
	if err != nil {
		return err
	}
	groups, err := loadIndustries(filepath.Join(p.dir, "company_industries.yaml"))
	if err != nil {
		return err
	}
	if len(raw) != 533 || len(p.scan.brands) != 5 || len(raw) != len(p.scan.targets) {
		return errors.New("production registry or parent mapping count mismatch")
	}
	families := map[string]int{}
	companies := map[string]bool{}
	keys := map[string]bool{}
	discovery, parked := 0, 0
	for i, t := range p.scan.targets {
		if t.ScopeKey() != raw[i].ScopeKey() || keys[t.HealthKey()] || groups[industryKey(t.Name)] == "" {
			return fmt.Errorf("unmapped, unstable or duplicate source %s", t.Name)
		}
		keys[t.HealthKey()] = true
		companies[canonical(t.Name)] = true
		if t.Platform == "manual_review" {
			parked++
			continue
		}
		if t.SourceActivation != "active" || adapters[t.Family()] == nil {
			return fmt.Errorf("unregistered platform %s", t.Platform)
		}
		switch t.Family() {
		case "workday":
			_, err = t.workdaySites()
		case "static_html":
			err = t.staticContract()
		case "browser_rendered_html":
			_, err = t.browserContract()
		case "sap_successfactors":
			_, err = t.sfProfile()
		}
		if err != nil {
			return fmt.Errorf("%s: %w", t.Name, err)
		}
		families[t.Platform]++
		if t.InventoryAuthority == "discovery_only" {
			discovery++
		}
	}
	for _, b := range p.scan.brands {
		if groups[industryKey(b.Child)] == "" || !companies[canonical(b.Parent)] {
			return fmt.Errorf("invalid mapping for %s", b.Child)
		}
	}
	if p.mode == "preflight" {
		if len(raw) != 533 || len(p.scan.brands) != 5 {
			return errors.New("production registry or mapping count mismatch")
		}
		if _, err = newStore(p.timing); err != nil {
			return err
		}
		if _, err = newSheets(ctx, p.dir, nil); err != nil {
			return err
		}
		_, err = fmt.Fprintln(p.outputWriter, "Production configuration and source-integrity preflight passed")
		return err
	}
	return p.printJSON(Object{"network_requests": 0, "configured_sources": len(raw), "canonical_companies": len(companies), "source_scopes": len(keys),
		"active_sources": len(raw) - parked, "parked": parked, "discovery_only": discovery, "active_platforms": len(families), "by_platform": families,
		"reviewed_adapters": len(adapters), "parent_mappings": len(p.scan.brands)})
}

func (p *pipeline) run(ctx context.Context) error {
	if p.mode == "dashboard" && !p.dry {
		if path := os.Getenv("PING_PUBLIC_REPORT_PATH"); path != "" {
			if f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600); err == nil {
				defer f.Close()
				if p.events.stream == nil {
					p.events.stream = f
				} else {
					p.events.stream = io.MultiWriter(p.events.stream, f)
				}
			}
		}
	}
	if err := p.events.stage("configuration", p.configure); err != nil {
		return err
	}
	if p.mode == "validate" || p.mode == "preflight" {
		return p.validate(ctx)
	}
	if p.dry {
		required := []string{}
		if p.scan.student && !p.audit {
			required = append(required, "SUPABASE_URL", "SUPABASE_SERVICE_ROLE_KEY")
			if !p.skipSheets {
				required = append(required, "GOOGLE_SHEET_ID", "GOOGLE_CREDENTIALS_PATH")
			}
		}
		return p.printJSON(Object{"mode": p.mode, "dry_run": true, "configured_companies": len(p.scan.targets), "locations": p.locations, "max_jobs": p.maxJobs,
			"scrapers": p.scrapers, "candidate_profile": p.profilePath, "freshness": p.timingPath, "include_new_grad": false, "audit": p.audit,
			"keywords": p.keywords, "required_environment": required, "network_requests": 0, "writes": 0})
	}
	if p.mode == "search" || p.mode == "student" {
		db, err := openJobs(ctx, filepath.Join("jobs", "jobsearch.db"))
		if err != nil {
			return err
		}
		defer db.Close()
		p.db = db
	}
	if p.mode == "search" || p.mode == "linkedin" {
		return p.search(ctx)
	}
	if p.mode == "dashboard" && !p.audit {
		receipts, err := startReceipts(os.Getenv("PING_ACQUISITION_RECEIPTS"), p.scan.targets, p.resume != "")
		if err != nil {
			fmt.Fprintln(p.diagnostic, "Acquisition receipt storage unavailable")
		}
		p.scan.receipts, p.events.receipts = receipts, receipts
		defer func() {
			if receipts.close() != nil {
				fmt.Fprintln(p.diagnostic, "Incomplete acquisition receipt")
			}
		}()
	}
	p.events.send("run_start", Object{"configured_companies": len(p.scan.targets)})
	p.scan.observe = p.events.company
	if p.audit {
		_, err := p.collect(ctx, emptyState())
		return err
	}
	err := p.events.stage("supabase_initialization", func() error {
		s, err := newStore(p.timing)
		if err != nil {
			return err
		}
		p.remote = s
		return s.validate(ctx)
	})
	if err != nil {
		return err
	}
	if p.mode == "retention" {
		p.remote.batchSize = p.batch
		plan, err := p.remote.retentionPlan(ctx, p.scan.now)
		if err != nil {
			return err
		}
		if plan["review_protocol"] != "admin-reviewed-plan-v1" {
			return errors.New("guarded retention migration required")
		}
		return p.printJSON(plan)
	}
	return p.synchronize(ctx)
}

func (p *pipeline) saveLocal(ctx context.Context, jobs []Job) error {
	saved, dupes, failed := 0, 0, 0
	for _, j := range jobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		added, err := p.db.save(ctx, j.localRow(time.Now()))
		switch {
		case err != nil:
			failed++
		case added:
			saved++
		default:
			dupes++
		}
	}
	fmt.Fprintf(p.outputWriter, "SQLite company jobs saved %d, existing %d, failed %d\n", saved, dupes, failed)
	if failed > 0 {
		return fmt.Errorf("%d SQLite writes failed", failed)
	}
	return nil
}

func (p *pipeline) collect(ctx context.Context, prior State) (syncInput, error) {
	w := reviewer()
	defer w.Close()
	p.scan.review = w
	start := time.Now()
	in := syncInput{started: p.scan.now}
	if p.publisher != nil {
		in.window = &p.publisher.window
	}
	if p.mode == "dashboard" && os.Getenv("PING_WORKDAY_POST_PAUSE_TRIAL") == "true" {
		p.events.trialDisabled()
	}
	err := p.events.stage("company_scanning", func() error {
		r, err := p.scan.run(ctx)
		r.Original = p.original
		in.report = r
		p.events.summary(r, p.scan, start, err == nil)
		return err
	})
	if err != nil {
		return in, err
	}
	r := in.report
	var diagnostics Object
	var life *Reconciliation
	var artifactRows []Object
	err = p.events.stage("job_ranking", func() error {
		jobs := r.jobs(true)
		if !p.scan.student {
			var err error
			in.ranked, err = (ranking{}).rank(ctx, w, jobs, false, p.keywords, p.locations)
			artifactRows = in.ranked
			return err
		}
		settings := ranking{Profile: p.scan.profile, Now: in.started, DiscoveryDays: in.window}
		if p.timing != nil {
			basis := observed
			if p.audit {
				basis = "audit_reference_time"
			}
			normalized := r.jobs(false)
			result, err := p.timing.reconcile(rowsOf(normalized), prior, r.evidence(), in.started, basis)
			if err != nil {
				return err
			}
			life = &result
			settings.Freshness, settings.Retention = result.Current, &p.timing.Retention
			if !p.audit {
				in.observations, err = lifecycleRows(normalized, result.Current)
				if err != nil {
					return err
				}
			}
		}
		var err error
		diagnostics, err = w.studentDiagnostics(ctx, r, life)
		if err != nil {
			return err
		}
		ranked, err := settings.rank(ctx, w, jobs, true, "", nil)
		if err != nil {
			return err
		}
		artifactRows, in.ranked = ranked, ranked
		// Sheets may additionally show recently discovered stale jobs. The
		// ranked review file has always used the ordinary retention policy.
		if in.window != nil && settings.Retention != nil && settings.Retention.DropStale {
			artifactRows = make([]Object, 0, len(ranked))
			for _, job := range ranked {
				if settings.Retention.current(job, in.started, false) {
					artifactRows = append(artifactRows, job)
				}
			}
		}
		return err
	})
	if err != nil {
		return in, err
	}
	p.events.send("ranking_summary", Object{"final_ranked_jobs": len(in.ranked)})
	paths := artifactNames(p.output, time.Now())
	cols := Object{"student": p.scan.student, "preferences": p.scan.profile != nil, "timing": p.timing != nil}
	if err := paths.write(ctx, w, r, artifactRows, cols, diagnostics, p.db == nil); err != nil {
		return in, err
	}
	in.coveragePath, in.rankedPath = paths.markdown, paths.ranked
	if p.db != nil {
		if err := p.saveLocal(ctx, r.jobs(true)); err != nil {
			return in, err
		}
	}
	in.elapsed = time.Since(start)
	fmt.Fprintf(p.outputWriter, "Checked %d sources, ranked %d jobs. Coverage %s\n%s\n%s\n", len(r.Results), len(in.ranked), compact(r.healthSummary()), paths.markdown, paths.ranked)
	return in, nil
}
