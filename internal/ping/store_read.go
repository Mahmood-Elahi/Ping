package ping

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

const activeColumns = "source_key,company,title,location,apply_url,relevance_score,positive_signals,first_seen_at,last_seen_at,first_seen_basis,source_posted_at,source_closes_at,source_platform,age_days,status,lifecycle_status,freshness_band,urgency_band,date_parse_errors,posting_date_basis:raw_data->>posting_date_basis"
const lifecycleColumns = "source_key,company,source_scope,title,location,apply_url,source_url,source_platform,first_seen_at,last_seen_at,first_seen_basis,source_posted_at,source_closes_at,removed_at,lifecycle_status,missing_successful_runs,date_parse_errors,posting_date_basis:raw_data->>posting_date_basis"
const ownershipColumns = "ownership_key,source_key,canonical_company,source_scope,source_scope_key,provider_source_key,last_seen_at,missing_successful_runs,lifecycle_status,removed_at"
const healthColumns = "source_key,company,source_scope,platform,consecutive_transient_failures,cooldown_until,last_failure_classification,last_successful_authoritative_inventory,updated_at"
const checkpointColumns = "source_scope_key,provider_identity,config_fingerprint,strategy_version,cursor,timestamp_watermark,last_successful_full_at,last_successful_incremental_at,last_forced_full_reason,representation_token,snapshot_checksum,ambiguous_since_last_full,updated_at"

// Retry the same keyset cursor. A timeout decreases this and subsequent
// page sizes. Duplicate checks also detect servers ignoring the cursor.
func (s *store) pages(ctx context.Context, table, columns, key string, activeOnly bool, visit func(Object) error) error {
	q := url.Values{"select": {columns}, "order": {key + ".asc"}}
	if activeOnly {
		q.Set("status", "eq.active")
		q.Set("is_ranked_output", "eq.true")
	}
	seen := map[string]bool{}
	size := 500
	for {
		var rows []Object
		for attempt := 1; ; attempt++ {
			q.Set("limit", strconv.Itoa(size))
			var err error
			rows, err = s.table(ctx, "GET", table, q, nil)
			if err == nil {
				break
			}
			var failure *serviceError
			if errors.As(err, &failure) && failure.timeout {
				size = max(100, size/2)
			}
			if err = s.retryAfter(ctx, err, attempt); err != nil {
				return err
			}
		}
		if len(rows) > size {
			return fmt.Errorf("oversized %s page", table)
		}
		for _, row := range rows {
			k := field(row, key)
			if k == "" || seen[k] {
				return fmt.Errorf("missing or duplicate %s cursor", table)
			}
			seen[k] = true
			if err := visit(row); err != nil {
				return err
			}
		}
		if len(rows) < size {
			return nil
		}
		q.Set(key, "gt."+field(rows[len(rows)-1], key))
	}
}

func (s *store) sourceHealth(ctx context.Context) (map[string]Health, error) {
	health := map[string]Health{}
	err := s.pages(ctx, "job_source_health", healthColumns, "source_key", false, func(row Object) error {
		var h Health
		if json.Unmarshal([]byte(compact(row)), &h) != nil || h.Streak < 0 {
			return fmt.Errorf("invalid source health")
		}
		health[h.Key] = h
		return nil
	})
	return health, err
}

func (s *store) state(ctx context.Context) (State, error) {
	state := emptyState()
	latest := ""
	err := s.pages(ctx, "tracked_jobs", lifecycleColumns, "source_key", false, func(row Object) error {
		row["source"] = field(row, "source", "source_platform")
		row["url"] = field(row, "source_url", "apply_url")
		row["missing_scan_count"] = max(0, number(row["missing_successful_runs"]))
		row["reappearance_count"] = max(0, number(row["reappearance_count"]))
		row["date_parse_errors"] = stringList(row["date_parse_errors"])
		state.Jobs[field(row, "source_key")] = row
		latest = max(latest, field(row, "last_seen_at"))
		return nil
	})
	if err != nil {
		return State{}, err
	}
	state.Updated = null(latest)
	err = s.pages(ctx, "tracked_job_source_scopes", ownershipColumns, "ownership_key", false, func(row Object) error {
		k, logical := field(row, "source_key"), field(row, "source_scope_key")
		entry := state.Jobs[k]
		if entry == nil {
			return nil
		}
		owners := obj(entry["scope_ownership"])
		if owners == nil {
			owners = Object{}
			entry["scope_ownership"] = owners
		}
		if logical == "" || owners[logical] != nil {
			return fmt.Errorf("malformed or duplicate persisted owner")
		}
		owners[logical] = Object{"source_scope": first(field(row, "source_scope"), "default"), "provider_source_key": first(field(row, "provider_source_key"), k),
			"last_seen_at": row["last_seen_at"], "missing_scan_count": max(0, number(row["missing_successful_runs"])),
			"lifecycle_status": first(field(row, "lifecycle_status"), active), "removed_at": row["removed_at"]}
		return nil
	})
	if err != nil {
		return State{}, err
	}
	return state, state.validate()
}

type dashboardData struct {
	Jobs   []Object
	Latest Object
}

func (s *store) dashboard(ctx context.Context, cfg *Timing, window *int) (dashboardData, error) {
	var data dashboardData
	now := s.clock()
	err := s.pages(ctx, "tracked_jobs", activeColumns, "source_key", true, func(row Object) error {
		if cfg != nil {
			annotation := cfg.annotation(row, now)
			for _, k := range []string{postedAt, "age_days", "freshness_band", "urgency_band", "posting_date_unverified", "date_parse_errors"} {
				row[k] = annotation[k]
			}
		}
		recent := window != nil && discovered(row, now, *window)
		if s.retention == nil || s.retention.current(row, now, recent) {
			row["discovery_only"] = s.retention != nil && s.retention.DropStale && row["freshness_band"] == "stale"
			data.Jobs = append(data.Jobs, row)
		}
		return nil
	})
	if err != nil {
		return data, err
	}
	latest, err := s.table(ctx, "GET", "scan_runs", url.Values{"select": {"*"}, "order": {"completed_at.desc"}, "limit": {"1"}}, nil)
	if err != nil {
		return data, err
	}
	if len(latest) > 0 {
		data.Latest = latest[0]
	}
	return data, nil
}

func validateCheckpoint(m Object, expected string) error {
	for _, k := range []string{"source_scope_key", "provider_identity", "config_fingerprint", "strategy_version"} {
		if field(m, k) == "" {
			return fmt.Errorf("missing checkpoint %s", k)
		}
	}
	if field(m, "source_scope_key") != expected {
		return fmt.Errorf("checkpoint scope mismatch")
	}
	for _, k := range []string{"cursor", "representation_token"} {
		if len([]rune(field(m, k))) > 2048 {
			return fmt.Errorf("oversized checkpoint %s", k)
		}
	}
	for _, k := range []string{"timestamp_watermark", "last_successful_full_at", "last_successful_incremental_at", "updated_at"} {
		if m[k] != nil {
			if _, err := referenceTime(field(m, k)); err != nil {
				return err
			}
		}
	}
	if m["snapshot_checksum"] != nil && !re(`^[0-9a-f]{64}$`).MatchString(field(m, "snapshot_checksum")) {
		return fmt.Errorf("malformed checkpoint checksum")
	}
	if _, ok := m["ambiguous_since_last_full"].(bool); !ok && m["ambiguous_since_last_full"] != nil {
		return fmt.Errorf("malformed ambiguity indicator")
	}
	return nil
}
func (s *store) checkpoints(ctx context.Context) (map[[2]string]Object, error) {
	out := map[[2]string]Object{}
	for {
		rows, err := s.table(ctx, "GET", "source_incremental_checkpoints", url.Values{"select": {checkpointColumns}, "order": {"source_scope_key.asc,provider_identity.asc"}, "offset": {strconv.Itoa(len(out))}, "limit": {"500"}}, nil)
		if err != nil {
			return nil, err
		}
		for _, m := range rows {
			id := [2]string{field(m, "source_scope_key"), field(m, "provider_identity")}
			if err := validateCheckpoint(m, id[0]); err != nil {
				return nil, err
			}
			if out[id] != nil {
				return nil, fmt.Errorf("duplicate checkpoint")
			}
			out[id] = m
		}
		if len(rows) < 500 {
			return out, nil
		}
	}
}

func healthPayload(rows []Health) []Object {
	out := make([]Object, len(rows))
	optional := func(t *time.Time) any {
		if t == nil {
			return nil
		}
		return iso(*t)
	}
	for i, h := range rows {
		out[i] = Object{"source_key": h.Key, "company": h.Company, "source_scope": h.Scope, "platform": h.Platform, "consecutive_transient_failures": h.Streak, "cooldown_until": optional(h.Until), "last_failure_classification": h.Classification, "last_successful_authoritative_inventory": optional(h.Success), "updated_at": iso(h.Updated)}
	}
	return out
}
