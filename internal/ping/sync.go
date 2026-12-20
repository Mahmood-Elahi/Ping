package ping

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"strconv"
	"time"
)

var syncCounters = []string{"inserted", "updated", "unchanged", "missing_incremented", "closed"}

type syncResult struct {
	counts      Object
	diagnostics Object
}

func validReceipt(m Object) bool {
	for _, k := range syncCounters {
		if integer(m[k]) < 0 {
			return false
		}
	}
	if n, ok := m["heartbeat_writes"]; ok && integer(n) < 0 {
		return false
	}
	return true
}

func (s *store) committed(ctx context.Context, p syncPlan) (map[[2]string]Object, error) {
	expected := map[[2]string]bool{}
	for _, scope := range p.Scopes {
		expected[[2]string{scope.Company, scope.Name}] = true
	}
	found := map[[2]string]Object{}
	for {
		page, err := s.table(ctx, "GET", "scan_source_syncs", url.Values{"select": {"company,source_scope,result"}, "scan_id": {"eq." + p.ID},
			"order": {"company.asc,source_scope.asc"}, "offset": {strconv.Itoa(len(found))}, "limit": {"200"}}, nil)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return found, nil
		}
		for _, row := range page {
			id := [2]string{field(row, "company"), field(row, "source_scope")}
			m := obj(row["result"])
			if !expected[id] || found[id] != nil || !validReceipt(m) {
				return nil, fmt.Errorf("unrecognized, repeated or invalid committed scope")
			}
			found[id] = m
		}
	}
}

func (s *store) syncSource(ctx context.Context, p syncPlan, scope syncScope, durable bool) (out Object, err error) {
	id := uuid4()
	if durable {
		id = uuid5(p.ID, scope.Key)
	}
	parts, err := chunks(scope.Rows, p.ChunkRows, p.ChunkBytes)
	if err != nil {
		return nil, err
	}
	size := 0
	for _, chunk := range parts {
		size += chunk.bytes
	}
	params := Object{"p_sync_id": id, "p_scan_id": p.ID, "p_company": scope.Company, "p_source_scope": scope.Name,
		"p_source_scope_key": scope.Key, "p_expected_chunks": len(parts), "p_expected_rows": len(scope.Rows),
		"p_expected_bytes": size, "p_reconcile_absence": scope.absence(), "p_protected_source_keys": scope.Protected,
		"p_close_after_missing_runs": p.Threshold, "p_seen_at": p.Scan["completed_at"], "p_checkpoint_candidate": scope.Checkpoint}
	defer func() {
		if err != nil {
			// Abort is harmless if finalization committed before a lost response.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_, _ = s.request(cleanup, "POST", "rpc/abort_student_job_source_sync", nil, Object{"p_sync_id": id}, "")
		}
	}()
	begin, err := s.rpc(ctx, "begin_student_job_source_sync", params, true)
	if err != nil {
		return nil, err
	}
	switch field(begin, "status") {
	case "finalized":
		out = obj(begin["result"])
	case "staging":
		for i, c := range parts {
			ack, err := s.rpc(ctx, "stage_student_job_source_chunk", Object{"p_sync_id": id, "p_chunk_number": i, "p_chunk_rows": len(c.rows),
				"p_chunk_bytes": c.bytes, "p_payload_hash": digest(compact(c.rows)), "p_jobs": c.rows}, true)
			if err != nil {
				return nil, err
			}
			if !contains(field(ack, "status"), "staged", "finalized") {
				return nil, fmt.Errorf("invalid staging acknowledgment")
			}
		}
		out, err = s.rpc(ctx, "finalize_student_job_source_sync", Object{"p_sync_id": id}, true)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("invalid staging session")
	}
	if !validReceipt(out) {
		return nil, fmt.Errorf("invalid finalization receipt")
	}
	return out, nil
}

func (s *store) execute(ctx context.Context, p syncPlan, durable, resume bool) (syncResult, error) {
	var result syncResult
	if err := p.validate(); err != nil {
		return result, err
	}
	if p.Threshold != s.threshold || p.ChunkRows != s.chunkRows || p.ChunkBytes != s.chunkBytes || p.Managed != (s.retention != nil) {
		return result, fmt.Errorf("frozen synchronization settings differ")
	}
	var receipts map[[2]string]Object
	if resume {
		var err error
		receipts, err = s.committed(ctx, p)
		if err != nil {
			return result, err
		}
	}
	counts := Object{}
	for _, k := range syncCounters {
		counts[k] = 0
	}
	var heartbeat any = 0
	totalRows, totalBytes := 0, 0
	start := time.Now()
	for _, scope := range p.Scopes {
		totalRows += len(scope.Rows)
		totalBytes += len(compact(scope.Rows))
		receipt := receipts[[2]string{scope.Company, scope.Name}]
		if receipt == nil {
			var err error
			receipt, err = s.syncSource(ctx, p, scope, durable || resume)
			if err != nil {
				return result, err
			}
		}
		for _, k := range syncCounters {
			counts[k] = integer(counts[k]) + integer(receipt[k])
		}
		if heartbeat != nil {
			if v := receipt["heartbeat_writes"]; v == nil {
				heartbeat = nil
			} else {
				heartbeat = integer(heartbeat) + integer(v)
			}
		}
	}
	var retention any
	if p.Managed {
		retention = Object{"status": "operator_managed"}
	}
	diag := Object{"scan_success": true, "publication_status": "pending", "normalized_jobs": p.Normalized, "ranked_jobs": p.Scan["jobs_retained"],
		"source_summary": p.Summary, "scan_runtime_seconds": p.Seconds, "missing_incremented": counts["missing_incremented"], "closed": counts["closed"],
		"retention": retention, "source_sync": Object{"source_count": len(p.Scopes), "payload_rows": totalRows, "payload_bytes": totalBytes,
			"over_age_correction_rows": p.Corrections, "heartbeat_writes": heartbeat, "chunk_row_limit": s.chunkRows,
			"chunk_byte_limit": s.chunkBytes, "elapsed_seconds": rounded(time.Since(start).Seconds(), 3)}}
	row := maps.Clone(p.Scan)
	row["id"], row["success"], row["failure_stage"], row["error_message"], row["diagnostics"] = p.ID, true, nil, nil, diag
	for _, k := range []string{"inserted", "updated", "unchanged"} {
		row["jobs_"+k] = counts[k]
	}
	if err := s.upsert(ctx, "scan_runs", "id", row); err != nil {
		return result, err
	}
	return syncResult{counts, diag}, nil
}

func (s *store) publicationStatus(ctx context.Context, id, status string, diagnostics Object, elapsed time.Duration) error {
	diag := maps.Clone(diagnostics)
	diag["scan_success"], diag["publication_status"], diag["runtime_seconds"] = true, status, rounded(elapsed.Seconds(), 3)
	values := Object{"completed_at": iso(s.clock()), "success": status != "failed", "diagnostics": diag, "failure_stage": nil, "error_message": nil}
	if status == "health_failed" {
		diag["publication_status"] = "skipped"
		values["success"], values["failure_stage"], values["error_message"] = false, "source_health_persistence", "Source health persistence failed"
	} else if status == "failed" {
		values["failure_stage"] = "google_sheets_publication"
		values["error_message"] = "Dashboard publication failed"
	}
	rows, err := s.table(ctx, "PATCH", "scan_runs", url.Values{"id": {"eq." + id}}, values)
	if err == nil && len(rows) != 1 {
		return fmt.Errorf("publication status update did not match a single scan")
	}
	return err
}

func (s *store) failedScan(ctx context.Context, started time.Time, stage string, r report, retained int) error {
	n := len(r.jobs(false))
	exclusions := Object{}
	for _, result := range r.Results {
		for k, v := range result.Exclusions {
			exclusions[k] = max(0, integer(exclusions[k])) + v
		}
	}
	row := Object{"id": uuid5(scanNamespace, iso(started)), "started_at": iso(started), "completed_at": iso(s.clock()), "success": false,
		"companies_checked": len(r.Results), "jobs_fetched": n, "jobs_retained": retained, "jobs_inserted": 0, "jobs_updated": 0, "jobs_unchanged": 0,
		"coverage_report_path": nil, "ranked_artifact_path": nil, "exclusion_counts": exclusions, "failure_stage": stage,
		"error_message": "Dashboard scan failed during " + stage, "diagnostics": Object{"stage": stage, "normalized_jobs": n, "ranked_jobs": retained, "source_summary": r.healthSummary()}}
	return s.upsert(ctx, "scan_runs", "id", row)
}
