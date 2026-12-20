package ping

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type artifacts struct {
	coverage, markdown, coverageCSV, failures, ranked, rankedCSV, jobs, diagnostics string
}

func artifactNames(dir string, now time.Time) artifacts {
	name := func(kind, ext string) string {
		return filepath.Join(dir, kind+"_"+now.Format("20060102_150405")+"."+ext)
	}
	return artifacts{name("company_careers_coverage", "json"), name("company_careers_coverage", "md"), name("company_careers_coverage", "csv"),
		name("company_careers_failures", "json"), name("company_careers_ranked", "json"), name("company_careers_ranked", "csv"),
		name("job_postings", "json"), name("student_search_diagnostics", "json")}
}

func writeFile(path string, fn func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".ping-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	writeErr := fn(f)
	err = f.Close()
	if writeErr != nil {
		return writeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func writeJSON(path string, value any) error {
	return writeFile(path, func(w io.Writer) error {
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		return enc.Encode(value)
	})
}

func writeText(path, text string) error {
	return writeFile(path, func(w io.Writer) error { _, err := io.WriteString(w, text); return err })
}

func (a artifacts) write(ctx context.Context, w *Worker, r report, ranked []Object, options Object, diagnostics Object, includeJobs bool) error {
	jobs := r.jobs(true)
	counts := map[string]int{}
	for _, j := range jobs {
		counts[j.Company]++
	}
	paths := Object{"coverage": a.coverage, "ranked": a.ranked, "failures": a.failures}
	if includeJobs {
		paths["jobs"] = a.jobs
	}
	fields := r.fields()
	options["coverage"], options["byCompany"], options["paths"] = fields["coverage"], counts, paths
	options["health"], options["original"] = r.healthSummary(), r.Original
	options["matched"], options["sources"], options["brands"] = len(jobs), len(r.Results), len(r.Mapped)
	report, err := w.evaluate(ctx, "coverage", options)
	if err != nil {
		return err
	}
	headers := stringList(report["rankedColumns"])
	failures := array(report["failures"])
	markdown, mdOK := report["markdown"].(string)
	csv, csvOK := report["csv"].(string)
	if !mdOK || !csvOK || failures == nil || len(headers) == 0 {
		return errProtocol
	}
	if err := writeJSON(a.coverage, fields); err != nil {
		return err
	}
	if err := writeJSON(a.failures, Object{"total_companies": len(r.Results), "failure_count": len(failures), "failures": failures}); err != nil {
		return err
	}
	if err := writeText(a.coverageCSV, csv); err != nil {
		return err
	}
	if err := writeJSON(a.ranked, ranked); err != nil {
		return err
	}
	err = writeFile(a.rankedCSV, func(out io.Writer) error {
		if _, err := fmt.Fprint(out, strings.Join(headers, ",")+"\r\n"); err != nil {
			return err
		}
		_, err := w.batches(ctx, "ranked_csv", Object{"headers": headers}, len(ranked), func(i int) any {
			row := Object{}
			for _, key := range headers {
				row[key] = ranked[i][key]
			}
			return row
		}, func(_ int, v any) error {
			line, ok := v.(string)
			if !ok {
				return errProtocol
			}
			_, err := io.WriteString(out, line)
			return err
		})
		return err
	})
	if err != nil {
		return err
	}
	if diagnostics != nil {
		if err := writeJSON(a.diagnostics, diagnostics); err != nil {
			return err
		}
	}
	if includeJobs && len(jobs) > 0 {
		if err := writeJSON(a.jobs, fields["jobs"]); err != nil {
			return err
		}
	}
	return writeText(a.markdown, markdown)
}
