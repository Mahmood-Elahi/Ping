package ping

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"
)

func (p *pipeline) initSheets(ctx context.Context) error {
	if p.skipSheets {
		return p.events.stage("google_sheets_initialization", nil)
	}
	return p.events.stage("google_sheets_initialization", func() error {
		if p.publisher == nil {
			s, err := newSheets(ctx, p.dir, nil)
			if err != nil {
				return err
			}
			p.publisher = s
		}
		_, err := p.publisher.request(ctx, "open spreadsheet", "?fields=spreadsheetId", nil)
		return err
	})
}

// A sealed snapshot is scoped to its original effective registry, credentials
// destination and settings. Never promote an incomplete or discovery source
// to an absence-authoritative session on replay.
func (s snapshot) checkRegistry(targets []Target) error {
	configured := map[string]Target{}
	health := map[string]Target{}
	for _, t := range targets {
		configured[t.ScopeKey()] = t
		health[t.HealthKey()] = t
	}
	if integer(s.Plan.Scan["companies_checked"]) != len(targets) {
		return errors.New("frozen company count mismatch")
	}
	for _, scope := range s.Plan.Scopes {
		t, ok := configured[scope.Key]
		if !ok || scope.Company != t.Name || t.SourceScope != scope.Name || scope.absence() && (t.InventoryAuthority != "authoritative" || t.SourceActivation != "active") {
			return errors.New("incompatible frozen source scope")
		}
	}
	for _, h := range s.Publication.Health {
		t, ok := health[field(h, "source_key")]
		if !ok || field(h, "company") != t.Name || field(h, "source_scope") != t.SourceScope || field(h, "platform") != t.Platform {
			return errors.New("incompatible source health identity")
		}
		delete(health, field(h, "source_key"))
	}
	return nil
}

func (p *pipeline) synchronize(ctx context.Context) (err error) {
	log := &p.events
	j := journal{p.remote, uuid4()}
	// Journal leases use wall time. Observations on retry use the frozen as-of.
	s := *p.remote
	s.clock = func() time.Time { return p.scan.now }
	durable := p.durable || p.resume != ""
	snap := snapshot{Version: 1, Schema: 1}
	if durable {
		snap.Identity, err = p.recoveryIdentity()
		if err != nil {
			return err
		}
	}
	sealed := ""
	defer func() {
		if err != nil && sealed != "" {
			err = errors.Join(err, j.release(ctx, sealed))
		}
	}()
	if p.resume != "" {
		err = log.stage("journal_check", func() error {
			loaded, e := j.load(ctx, p.resume, snap.Identity)
			if e != nil {
				return e
			}
			sealed = p.resume
			snap = loaded
			if e = snap.checkRegistry(p.scan.targets); e != nil {
				return e
			}
			p.scan.now, e = referenceTime(field(snap.Plan.Scan, "completed_at"))
			return e
		})
		if err != nil {
			return err
		}
	} else if durable {
		if err = log.stage("journal_check", func() error { return j.idle(ctx) }); err != nil {
			return err
		}
	}
	prior := emptyState()
	if p.resume == "" {
		err = log.stage("lifecycle_state_retrieval", func() error {
			health, e := s.sourceHealth(ctx)
			if e != nil {
				return e
			}
			p.scan.states = health
			if p.timing != nil {
				prior, e = s.state(ctx)
			}
			return e
		})
		if err != nil {
			return err
		}
	}
	if err = p.initSheets(ctx); err != nil {
		return err
	}

	var in syncInput
	failed := func(stage string, cause error) error {
		if sealed != "" {
			return cause
		}
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return errors.Join(cause, s.failedScan(finish, p.scan.now, stage, in.report, len(in.ranked)))
	}
	var health []Health
	if p.resume == "" {
		in, err = p.collect(ctx, prior)
		if err != nil {
			return failed("scan_pipeline", err)
		}
		snap.Plan, err = s.prepare(in)
		if err != nil {
			return failed("supabase_synchronization", err)
		}
		health = in.report.healthRows(p.scan.states, p.scan.now)
		snap.Publication = in.report.publicationInput(health)
		if durable {
			err = log.stage("journal_freeze", func() error {
				if e := snap.checkRegistry(p.scan.targets); e != nil {
					return e
				}
				return j.freeze(ctx, snap, os.Getenv("GITHUB_RUN_ID"))
			})
			if err != nil {
				return failed("journal_freeze", err)
			}
			sealed = snap.Plan.ID
		}
	}
	var result syncResult
	err = log.stage("supabase_synchronization", func() error {
		var e error
		result, e = s.execute(ctx, snap.Plan, durable, p.resume != "")
		return e
	})
	if err != nil {
		return failed("supabase_synchronization", err)
	}
	log.send("sync_summary", result.counts)
	err = log.stage("source_health_persistence", func() error {
		if rows := snap.Publication.Health; len(rows) > 0 {
			return s.upsert(ctx, "job_source_health", "source_key", rows)
		}
		return nil
	})
	if err != nil {
		// The source transactions and scan counters have already committed.
		// Preserve the journal for durable recovery or mark the existing row.
		if sealed != "" {
			return err
		}
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return errors.Join(err, s.publicationStatus(finish, snap.Plan.ID, "health_failed", result.diagnostics, time.Since(p.started)))
	}
	if p.resume == "" {
		p.cooldowns(health)
	}
	if p.mode == "dashboard" {
		if err = p.publish(ctx, &s, snap, result); err != nil {
			return err
		}
	}
	if sealed != "" {
		if err = j.complete(ctx, sealed); err != nil {
			return err
		}
		sealed = ""
	}
	log.send("run_summary", Object{"runtime_seconds": elapsed(p.started)})
	return p.printJSON(Object{"scan_id": snap.Plan.ID, "synchronization": result.counts})
}

func (p *pipeline) cooldowns(updated []Health) {
	if p.events.stream == nil && p.scan.receipts == nil {
		return
	}
	health := maps.Clone(p.scan.states)
	if health == nil {
		health = map[string]Health{}
	}
	for _, h := range updated {
		health[h.Key] = h
	}
	for i, t := range p.scan.targets {
		h, ok := health[t.HealthKey()]
		p.scan.receipts.cooldown(i, h, ok)
		if h.active(p.scan.now) && publicCompany(t.Name) {
			p.events.send("source_cooldown", Object{"name": t.Name, "cooldown_until": timestamp(*h.Until), "consecutive_transient_failures": h.Streak})
		}
	}
}

func (p *pipeline) publish(ctx context.Context, s *store, snap snapshot, result syncResult) (err error) {
	id := snap.Plan.ID
	log := &p.events
	status := "skipped"
	if p.publisher == nil {
		log.stage("dashboard_data_retrieval", nil)
		log.stage("google_sheets_publication", nil)
	} else {
		defer func() {
			if err == nil {
				return
			}
			finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			err = errors.Join(err, s.publicationStatus(finish, id, "failed", result.diagnostics, time.Since(p.started)))
		}()
		var data dashboardData
		err = log.stage("dashboard_data_retrieval", func() error {
			var e error
			data, e = s.dashboard(ctx, p.timing, &p.publisher.window)
			if e != nil {
				return e
			}
			if data.Latest == nil || data.Latest["id"] != id {
				return errors.New("dashboard scan changed before publication")
			}
			preview := maps.Clone(result.diagnostics)
			preview["scan_success"], preview["publication_status"], preview["runtime_seconds"] = true, "publishing", elapsed(p.started)
			data.Latest["diagnostics"] = preview
			return nil
		})
		if err != nil {
			return err
		}
		var counts Object
		err = log.stage("google_sheets_publication", func() error {
			var cfg Timing
			var e error
			if p.timing != nil {
				cfg = *p.timing
			} else {
				cfg, e = LoadTiming(filepath.Join(p.dir, "freshness.yaml"))
				if e != nil {
					return e
				}
			}
			counts, e = p.publisher.publish(ctx, data, snap.Publication, cfg, p.scan.now)
			return e
		})
		if err != nil {
			return err
		}
		log.send("sheets_summary", counts)
		fmt.Fprintln(p.outputWriter, "Google Sheets", compact(counts))
		status = "published"
	}
	return log.stage("publication_status_persistence", func() error {
		return s.publicationStatus(ctx, id, status, result.diagnostics, time.Since(p.started))
	})
}
