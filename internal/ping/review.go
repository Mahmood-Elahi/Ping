package ping

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"
)

var reviewScript = "internal/review/worker.mjs"

func reviewer() *Worker { return &Worker{Script: reviewScript, review: true} }

// Review workers have no browser session, network credentials or authority
// over provider identities. A protocol failure aborts the scan before sync.
func (w *Worker) evaluate(ctx context.Context, op string, args Object) (Object, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	f, err := w.call(ctx, op, args, nil)
	if err != nil {
		return nil, fmt.Errorf("review %s: %w", op, err)
	}
	return f.Data, nil
}

// Limit both row count and encoded bytes. An unusually large single job
// still has to fit the hard frame limit. Never truncate evidence to fit.
func (w *Worker) batches(ctx context.Context, op string, settings Object, n int, row func(int) any, consume func(int, any) error) ([]Object, error) {
	var summaries []Object
	for start := 0; start < n; {
		var batch []json.RawMessage
		size := 0
		for i := start; i < n && len(batch) < 256 && size < 2<<20; i++ {
			data, err := json.Marshal(row(i))
			if err != nil {
				return nil, err
			}
			batch = append(batch, data)
			size += len(data)
		}
		args := maps.Clone(settings)
		args["rows"] = batch
		data, err := w.evaluate(ctx, op, args)
		if err != nil {
			return nil, err
		}
		rows := array(data["rows"])
		if len(rows) != len(batch) {
			return nil, errProtocol
		}
		for i, item := range rows {
			if err := consume(start+i, item); err != nil {
				return nil, err
			}
		}
		if op == "filter" && settings["student"] == true {
			summary := obj(data["summary"])
			if integer(summary["total_normalized_jobs"]) != len(batch) {
				return nil, errProtocol
			}
			summaries = append(summaries, summary)
		}
		start += len(batch)
	}
	return summaries, nil
}

func (j *Job) annotateEducation(e Object) error {
	if !contains(field(e, "education_eligibility"), "undergraduate_allowed", "graduate_only", "ambiguous", "not_stated") || field(e, "education_reason") == "" {
		return errProtocol
	}
	if j.Raw == nil {
		j.Raw = Object{}
	}
	for _, k := range []string{"education_eligibility", "education_evidence", "education_reason"} {
		value, ok := e[k].(string)
		if !ok {
			return errProtocol
		}
		j.Raw[k] = value
	}
	if e["education_eligibility"] == "graduate_only" {
		j.Raw["exclusion_reason"] = "graduate_only"
	} else if j.Raw["exclusion_reason"] == "graduate_only" {
		delete(j.Raw, "exclusion_reason")
	}
	return nil
}

func (w *Worker) studentDiagnostics(ctx context.Context, r report, life *Reconciliation) (Object, error) {
	var parts []Object
	total := 0
	for _, result := range r.Results {
		parts = append(parts, result.summaries...)
		total += len(result.Jobs)
	}
	out, err := w.evaluate(ctx, "diagnostics", Object{"parts": parts})
	if err != nil {
		return nil, err
	}
	if integer(out["total_normalized_jobs"]) != total {
		return nil, errProtocol
	}
	if life != nil {
		out["freshness"], out["date_parse_error_count"] = life.Summary, len(life.Failures)
		out["date_parse_failures"], out["date_diagnostic_counts"] = life.Failures, life.Diagnostics
	}
	return out, nil
}
