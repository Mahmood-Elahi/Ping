package ping

import (
	"cmp"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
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

func csvText(v any) string {
	switch x := v.(type) {
	case *int:
		if x != nil {
			return fmt.Sprint(*x)
		}
		return ""
	case bool:
		if x {
			return "True"
		}
		return "False"
	}
	return fmt.Sprint(cell(v))
}

func writeCSV(path string, headers []string, rows []Object) error {
	return writeFile(path, func(w io.Writer) error {
		writer := csv.NewWriter(w)
		writer.UseCRLF = true
		if err := writer.Write(headers); err != nil {
			return err
		}
		values := make([]string, len(headers))
		for _, row := range rows {
			for i, key := range headers {
				values[i] = csvText(row[key])
			}
			if err := writer.Write(values); err != nil {
				return err
			}
		}
		writer.Flush()
		return writer.Error()
	})
}

func rankedColumns(student, preferences, timing bool) []string {
	cols := []string{"company", "title", "location"}
	if !student {
		return append(cols, strings.Fields("relevance_score relevance_band relevance_reasons relevance_penalties url source updated_at")...)
	}
	if timing {
		cols = append(cols, strings.Fields(`freshness_band age_days freshness_age_source source_posted_at first_seen_at first_seen_age_hours last_seen_at first_seen_basis source_closes_at deadline_days_remaining urgency_band urgency_score urgency_reasons lifecycle_status missing_scan_count status is_active removed_at freshness_reasons date_parse_errors`)...)
	}
	if preferences {
		cols = append(cols, strings.Fields(`role_relevance_score candidate_preference_score ranking_score term_match duration_months duration_match geography_match work_arrangement matched_domain_clusters domain_match_score multi_domain_bonus candidate_preference_reasons international_work_authorization_required`)...)
	}
	return append(cols, strings.Fields(`relevance_score relevance_band matched_categories title_signals matching_rule seasons positive_signals negative_signals location_status education_eligibility education_reason education_evidence url source updated_at`)...)
}

var coverageColumns = strings.Fields(`company status matched_count fetched_count scan_state source_health_code source_activation_state inventory_authority positive_inventory_usable result_authority authoritative_for_absence can_reconcile_absence scan_completeness_reason stop_reason terminal_evidence_type total_available platform source error error_type remediation coverage_relationship canonical_parent parent_scan_status mapped_jobs mapping_enabled match_field warnings`)
var statusOrder = []string{"fetched", "fetched_no_matching_roles", "manual_review_required", "failed_technical", "not_implemented", "partial_linkedin_only", "covered_via_parent_source", "mapped_no_current_jobs", "parent_failed_technical", "parent_source_not_configured"}

func (r report) orderedCoverage() ([]Object, []Object) {
	rows := r.coverage()
	order := func(m Object) int {
		if i := slices.Index(statusOrder, field(m, "status")); i >= 0 {
			return i
		}
		return len(statusOrder)
	}
	slices.SortStableFunc(rows, func(a, b Object) int {
		return cmp.Or(cmp.Compare(order(a), order(b)), strings.Compare(field(a, "company"), field(b, "company")))
	})
	failures := []Object{}
	for _, m := range rows {
		if contains(field(m, "status"), statusOrder[2:6]...) {
			failures = append(failures, m)
		}
	}
	return rows, failures
}

func sourceLabel(m Object) string {
	if s := field(m, "parent_source", "slug"); s != "" {
		return s
	}
	if s := field(m, "tenant"); s != "" {
		if id := field(m, "site_id"); id != "" {
			return s + ":" + id
		}
		return s
	}
	return strings.Join(stringList(m["site_ids"]), ", ")
}
func coverageCSVRows(rows []Object) []Object {
	out := make([]Object, len(rows))
	for i, row := range rows {
		m := maps.Clone(row)
		m["source"] = sourceLabel(m)
		m["inventory_authority"] = first(field(m, "inventory_authority"), "authoritative")
		m["result_authority"] = first(field(m, "result_authority"), "incomplete")
		m["coverage_relationship"] = first(field(m, "coverage_relationship"), "canonical_source")
		m["parent_scan_status"] = field(m, "parent_scan_status", "status")
		m["scan_state"] = field(m, "scan_state", "scan_health")
		for _, k := range []string{"positive_inventory_usable", "authoritative_for_absence", "can_reconcile_absence"} {
			m[k] = valueOr(m, k, false)
		}
		out[i] = m
	}
	return out
}

func note(m Object) string {
	switch {
	case field(m, "error") != "":
		return field(m, "error")
	case m["status"] == "fetched_no_matching_roles":
		return "Fetched successfully. No roles matched current filters."
	case m["status"] == "fetched":
		return "Fetched successfully."
	case m["coverage_relationship"] == "parent_company_source":
		return fmt.Sprintf("Covered via %s with %v exact mapped jobs.", m["canonical_parent"], m["mapped_jobs"])
	}
	return ""
}

func (a artifacts) coverageText(r report, rows, failures []Object, includeJobs bool) string {
	var md strings.Builder
	line := func(pattern string, values ...any) { fmt.Fprintf(&md, pattern+"\n", values...) }
	row := func(values ...any) {
		s := make([]string, len(values))
		for i, v := range values {
			s[i] = strings.ReplaceAll(clean(csvText(v)), "|", "\\|")
		}
		line("| %s |", strings.Join(s, " | "))
	}
	health := r.healthSummary()
	jobs := r.jobs(true)
	line("# Company Careers Coverage\n\n## Summary\n")
	line("- Canonical sources checked: %d\n- Mapped child brands represented: %d\n- Matched jobs: %d", len(r.Results), len(r.Brands), len(jobs))
	line("- Coverage health: %s\n- Complete sources: %d\n- Incomplete sources: %d\n- Failed sources: %d", health["coverage_health"], health["complete"], health["incomplete"], health["failed"])
	if len(r.Original) > 0 {
		line("- Original-list companies covered: %v/%v", r.Original["total_original_companies_covered"], r.Original["original_list_total"])
		line("- Mapped child brands covered: %v", r.Original["mapped_child_brands_covered"])
	}
	counts := map[string]int{}
	for _, m := range rows {
		counts[field(m, "status")]++
	}
	for _, name := range append(slices.Clone(statusOrder), "cooldown_skipped") {
		if counts[name] > 0 {
			line("- %s: %d", name, counts[name])
		}
	}
	line("\n## Artifacts\n")
	if includeJobs && len(jobs) > 0 {
		line("- Jobs output: `%s`", a.jobs)
	}
	line("- Ranked review output: `%s`\n- Coverage JSON: `%s`\n- Failure JSON: `%s`", a.ranked, a.coverage, a.failures)
	if len(failures) > 0 {
		line("\n## Failures And Manual Follow-Up\n\n| Company | Status | Error Type | Error | Remediation |\n|---|---|---|---|---|")
		for _, m := range failures {
			row(m["company"], m["status"], m["error_type"], m["error"], m["remediation"])
		}
	}
	line("\n## Company Coverage\n\n| Company | Status | Matched | Fetched | Platform | Source | Notes |\n|---|---:|---:|---:|---|---|---|")
	for _, m := range rows {
		row(m["company"], m["status"], m["matched_count"], m["fetched_count"], m["platform"], sourceLabel(m), note(m))
	}
	if len(jobs) > 0 {
		line("\n## Matched Jobs By Company\n\n| Company | Count |\n|---|---:|")
		byCompany := map[string]int{}
		for _, j := range jobs {
			byCompany[j.Company]++
		}
		for _, company := range slices.SortedFunc(maps.Keys(byCompany), func(a, b string) int { return cmp.Or(cmp.Compare(byCompany[b], byCompany[a]), strings.Compare(a, b)) }) {
			row(company, byCompany[company])
		}
	}
	return md.String()
}

func (a artifacts) write(r report, ranked []Object, cols []string, diagnostics Object, includeJobs bool) error {
	rows, failures := r.orderedCoverage()
	if err := writeJSON(a.coverage, r.fields()); err != nil {
		return err
	}
	if err := writeJSON(a.failures, Object{"total_companies": len(r.Results), "failure_count": len(failures), "failures": failures}); err != nil {
		return err
	}
	if err := writeCSV(a.coverageCSV, coverageColumns, coverageCSVRows(rows)); err != nil {
		return err
	}
	if err := writeJSON(a.ranked, ranked); err != nil {
		return err
	}
	if err := writeCSV(a.rankedCSV, cols, ranked); err != nil {
		return err
	}
	if diagnostics != nil {
		if err := writeJSON(a.diagnostics, diagnostics); err != nil {
			return err
		}
	}
	if jobs := r.jobs(true); includeJobs && len(jobs) > 0 {
		if err := writeJSON(a.jobs, rowsOf(jobs)); err != nil {
			return err
		}
	}
	return writeFile(a.markdown, func(w io.Writer) error {
		_, err := io.WriteString(w, a.coverageText(r, rows, failures, includeJobs))
		return err
	})
}
