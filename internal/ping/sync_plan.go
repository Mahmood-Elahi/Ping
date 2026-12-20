package ping

import (
	"fmt"
	"maps"
	"slices"
	"time"
)

type syncScope struct {
	Company    string   `json:"company"`
	Name       string   `json:"source_scope"`
	Key        string   `json:"source_scope_key"`
	Rows       []Object `json:"rows"`
	Authority  *string  `json:"authority"`
	Protected  []string `json:"protected_source_keys"`
	Checkpoint Object   `json:"checkpoint"`
}

func (s syncScope) absence() bool {
	return s.Authority != nil && *s.Authority == "authoritative_inventory"
}

type syncPlan struct {
	ID          string      `json:"scan_id"`
	Scan        Object      `json:"scan"`
	Scopes      []syncScope `json:"scopes"`
	Threshold   int         `json:"close_after_missing_runs"`
	ChunkRows   int         `json:"sync_chunk_rows"`
	ChunkBytes  int         `json:"sync_chunk_bytes"`
	Managed     bool        `json:"retention_managed"`
	Normalized  int         `json:"normalized_jobs"`
	Summary     Object      `json:"source_summary"`
	Seconds     *float64    `json:"scan_runtime_seconds"`
	Corrections int         `json:"over_age_correction_rows"`
}
type syncInput struct {
	report                   report
	ranked, observations     []Object
	started                  time.Time
	elapsed                  time.Duration
	coveragePath, rankedPath string
	window                   *int
	checkpoints              map[string]Object
}

func (s *store) prepare(in syncInput) (syncPlan, error) {
	seen := s.clock().UTC()
	elapsed := rounded(in.elapsed.Seconds(), 3)
	p := syncPlan{
		ID: uuid5(scanNamespace, iso(in.started)), Threshold: s.threshold, ChunkRows: s.chunkRows, ChunkBytes: s.chunkBytes, Managed: s.retention != nil,
		Summary: in.report.healthSummary(), Seconds: &elapsed, Scopes: []syncScope{},
	}
	byScope := map[string]*syncScope{}
	exclusions := Object{}
	for _, r := range in.report.Results {
		p.Normalized += len(r.Jobs)
		for reason, n := range r.Exclusions {
			exclusions[reason] = max(0, integer(exclusions[reason])) + n
		}
		key, err := scopeKey(r.Target.Name, r.Target.SourceScope)
		if err != nil || byScope[key] != nil {
			return p, fmt.Errorf("ambiguous source scope")
		}
		scope := &syncScope{Company: r.Target.Name, Name: r.Target.SourceScope, Key: key, Rows: []Object{}, Protected: r.protectedKeys()}
		if r.Authoritative() {
			scope.Authority = ptr("authoritative_inventory")
		} else if r.Authority == "positive_only" && r.Usable {
			scope.Authority = ptr("positive_only")
		}
		byScope[key] = scope
	}
	for key, c := range in.checkpoints {
		scope := byScope[key]
		if scope == nil || scope.Authority == nil {
			return p, fmt.Errorf("incomplete scope cannot advance a checkpoint")
		}
		scope.Checkpoint = c
	}
	rows := map[[2]string]Object{}
	rankedIDs := map[string]bool{}
	for ix, list := range [][]Object{in.observations, in.ranked} {
		ranked := ix == 1
		for _, m := range list {
			key, err := scopeKey(field(m, "company"), field(m, "source_scope"))
			scope := byScope[key]
			if err != nil || scope == nil || scope.Company != field(m, "company") {
				return p, fmt.Errorf("observation outside configured source scope")
			}
			if r := s.retention; r != nil {
				if ranked {
					if !r.current(m, seen, in.window != nil && discovered(m, seen, *in.window)) {
						continue
					}
				} else if !r.persist(m, seen) {
					if m["posting_date_corrected"] == true {
						p.Corrections++
					} else {
						j, err := identityJob(m)
						if err != nil {
							return p, err
						}
						scope.Protected = append(scope.Protected, j.ProviderKey())
						continue
					}
				}
			}
			payload, err := trackedPayload(m, seen)
			if err != nil {
				return p, err
			}
			payload["is_ranked_output"] = ranked
			id := [2]string{key, field(payload, "source_key")}
			if old := rows[id]; old != nil {
				for _, k := range []string{"company", "title", "source_url", "provider_source_key"} {
					if old[k] != payload[k] {
						return p, fmt.Errorf("conflicting jobs share a scoped identity")
					}
				}
				if !ranked {
					continue
				}
				if old["is_ranked_output"] == true && compact(old) != compact(payload) {
					return p, fmt.Errorf("inconsistent duplicate ranking")
				}
			}
			if ranked {
				rankedIDs[id[1]] = true
			}
			rows[id] = payload
		}
	}
	for _, id := range slices.SortedFunc(maps.Keys(rows), func(a, b [2]string) int { return compareScope(a, b) }) {
		scope := byScope[id[0]]
		scope.Rows = append(scope.Rows, stageRow(rows[id]))
	}
	for _, key := range slices.Sorted(maps.Keys(byScope)) {
		scope := byScope[key]
		if !scope.absence() && len(scope.Rows) == 0 && len(scope.Protected) == 0 && scope.Checkpoint == nil {
			continue
		}
		slices.Sort(scope.Protected)
		scope.Protected = slices.Compact(scope.Protected)
		p.Scopes = append(p.Scopes, *scope)
	}
	p.Scan = Object{"started_at": iso(in.started), "completed_at": iso(seen), "companies_checked": len(in.report.Results),
		"jobs_fetched": p.Normalized, "jobs_retained": len(rankedIDs), "exclusion_counts": exclusions,
		"coverage_report_path": null(in.coveragePath), "ranked_artifact_path": null(in.rankedPath)}
	return p, p.validate()
}

func compareScope(a, b [2]string) int { return slices.Compare(a[:], b[:]) }

func (p syncPlan) validate() error {
	invalid := fmt.Errorf("invalid synchronization plan")
	if p.ID != uuid5(scanNamespace, field(p.Scan, "started_at")) || p.Threshold < 2 || p.ChunkRows < 1 || p.ChunkRows > 200 || p.ChunkBytes < 2 || p.ChunkBytes > 524288 || p.Scopes == nil || p.Summary == nil || p.Normalized < 0 || p.Corrections < 0 || obj(p.Scan["exclusion_counts"]) == nil {
		return invalid
	}
	for _, k := range []string{"started_at", "completed_at"} {
		if _, err := referenceTime(field(p.Scan, k)); err != nil {
			return invalid
		}
	}
	for _, k := range []string{"companies_checked", "jobs_fetched", "jobs_retained"} {
		if integer(p.Scan[k]) < 0 {
			return invalid
		}
	}
	for _, k := range []string{"coverage_report_path", "ranked_artifact_path"} {
		if _, ok := p.Scan[k].(string); !ok && p.Scan[k] != nil {
			return invalid
		}
	}
	seen := map[string]bool{}
	for _, scope := range p.Scopes {
		key, err := scopeKey(scope.Company, scope.Name)
		if err != nil || key != scope.Key || scope.Name == "" || seen[key] || scope.Rows == nil || scope.Protected == nil {
			return invalid
		}
		seen[key] = true
		if scope.Authority != nil && !contains(*scope.Authority, "incomplete", "positive_only", "authoritative_inventory") {
			return invalid
		}
		for _, k := range scope.Protected {
			if k == "" {
				return invalid
			}
		}
		if scope.Checkpoint != nil {
			if scope.Authority == nil || *scope.Authority == "incomplete" || len(compact(scope.Checkpoint)) > 16384 || validateCheckpoint(scope.Checkpoint, key) != nil {
				return invalid
			}
		}
		jobs := map[string]bool{}
		for _, row := range scope.Rows {
			k := field(row, "source_key")
			if jobs[k] || row["source_scope"] != scope.Name || row["source_scope_key"] != key || row["company"] != scope.Company {
				return invalid
			}
			jobs[k] = true
			for _, column := range []string{"source_key", "provider_source_key", "title", "source_platform", "first_seen_at", "last_seen_at", "status", "lifecycle_status"} {
				if text, ok := row[column].(string); !ok || text == "" {
					return invalid
				}
			}
		}
		if _, err := chunks(scope.Rows, p.ChunkRows, p.ChunkBytes); err != nil {
			return err
		}
	}
	return nil
}
