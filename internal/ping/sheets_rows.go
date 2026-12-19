package ping

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/cases"
)

const (
	newJobs      = "New Jobs"
	activeJobs   = "Active Jobs"
	companiesTab = "Companies"
	statusTab    = "System Status"
)

var industries = []string{"Tech & AI", "Chips & Hardware", "Mobility & Robotics", "Energy & Industrial", "Finance & Fintech", "Consumer & Health"}
var managedTabs = slices.Concat([]string{newJobs, activeJobs}, industries, []string{companiesTab, statusTab})

type column struct {
	title string
	width int
	wrap  bool
}

var jobColumns = []column{
	{"Score", 70, false}, {"Company", 150, false}, {"Position", 320, true}, {"Location", 240, true},
	{"Posting Age", 155, false}, {"Urgency", 110, false}, {"Why", 300, true}, {"Apply", 240, false},
}

func columns(name string) []column {
	switch name {
	case newJobs:
		return slices.Concat(jobColumns, []column{{"Recent Activity", 220, false}, {"Employer Posted", 145, false}, {"Ping Discovered", 145, false}})
	case companiesTab:
		return []column{{"Company", 170, false}, {"Platform", 130, false}, {"Enabled", 90, false}, {"Latest Scan Status", 240, true}, {"Coverage Relationship", 190, true}, {"Canonical Parent", 170, false}, {"Mapped Jobs", 100, false}}
	case statusTab:
		return []column{{"Metric", 220, true}, {"Value", 320, true}}
	}
	return jobColumns
}

func industryKey(name string) string { return cases.Fold().String(strings.TrimSpace(name)) }

func loadIndustries(path string) (map[string]string, error) {
	var root Object
	if err := readYAML(path, &root); err != nil {
		return nil, err
	}
	groups := obj(root["industry_groups"])
	if len(groups) != len(industries) {
		return nil, fmt.Errorf("expected six industry groups")
	}
	out := map[string]string{}
	for _, group := range industries {
		names := array(groups[group])
		if names == nil {
			return nil, fmt.Errorf("missing company list for %q", group)
		}
		for _, v := range names {
			name, _ := v.(string)
			k := industryKey(name)
			if k == "" || out[k] != "" {
				return nil, fmt.Errorf("blank or duplicate company in %q", group)
			}
			out[k] = group
		}
	}
	return out, nil
}

func valueOr(m Object, key string, fallback any) any {
	if v, ok := m[key]; ok {
		return v
	}
	return fallback
}

func cell(v any) any {
	var parts []string
	switch x := v.(type) {
	case nil:
		return ""
	case Object:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			parts = append(parts, fmt.Sprintf("%s=%v", k, cell(x[k])))
		}
	case []string:
		for _, s := range x {
			parts = append(parts, strings.TrimSpace(s))
		}
	case []any:
		for _, a := range x {
			if a != nil {
				parts = append(parts, strings.TrimSpace(fmt.Sprint(a)))
			}
		}
	default:
		return v
	}
	return strings.Join(parts, "; ")
}

// The presentation layer also accepts legacy dates and epoch milliseconds.
// These display conversions never grant posting or absence authority.
func sheetTime(v any) time.Time {
	s := str(v)
	if t := parseTime(s); !t.IsZero() {
		return t
	}
	if re("^[0-9]+$").MatchString(s) {
		v = json.Number(s)
	}
	switch v.(type) {
	case int, int64, json.Number, float64, time.Time:
		if s == "0" {
			return time.Unix(0, 0).UTC()
		}
		return parseTime(sourceDate(v, time.Time{}))
	}
	for _, layout := range []string{"January 2, 2006", "Jan 2, 2006", "1/2/2006", "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if d, err := time.Parse(layout, clean(s)); err == nil {
			return d
		}
	}
	return time.Time{}
}
func sheetTimestamp(v any) string {
	if t := sheetTime(v); !t.IsZero() {
		return t.Format(time.RFC3339)
	}
	return ""
}

func jobRow(m Object) []any {
	band := "Posting Date Unknown"
	if b := field(m, "freshness_band"); b != "" && field(m, postedAt) != "" {
		band = titleCase(b)
	}
	return []any{cell(valueOr(m, "relevance_score", m["score"])), cell(m["company"]), cell(valueOr(m, "title", m["position"])), cell(m["location"]), band, cell(m["urgency_band"]), cell(m["positive_signals"]), cell(valueOr(m, "apply_url", m["url"]))}
}

func activity(m Object, posted, recent bool) []any {
	var labels []string
	if posted {
		labels = append(labels, "Newly Posted")
	}
	if recent {
		labels = append(labels, "Recently Discovered")
	}
	date := field(m, postedAt)
	date = date[:min(10, len(date))]
	if date != "" && m["posting_date_basis"] == "relative" {
		date = "Approx. " + date
	}
	seen := ""
	if t := sheetTime(m["first_seen_at"]); !t.IsZero() && contains(field(m, "first_seen_basis"), "", observed) {
		seen = t.Format(time.DateOnly)
	}
	return []any{strings.Join(labels, " / "), date, seen}
}
func compareRows(a, b Object) int {
	score := func(m Object) int { return number(valueOr(m, "relevance_score", valueOr(m, "score", 0))) }
	if n := cmp.Compare(score(b), score(a)); n != 0 {
		return n
	}
	if n := sheetTime(b["first_seen_at"]).Compare(sheetTime(a["first_seen_at"])); n != 0 {
		return n
	}
	if n := foldCompare(field(a, "company"), field(b, "company")); n != 0 {
		return n
	}
	return foldCompare(field(a, "title", "position"), field(b, "title", "position"))
}

func (p publication) companyRows() [][]any {
	rows := make([][]any, 0, len(p.Companies))
	for _, m := range p.Companies {
		name := field(m, "name", "company")
		enabled := "yes"
		if valueOr(m, "enabled", true) != true {
			enabled = "no"
		}
		status := cell(m["status"])
		if s, ok := p.Statuses[name]; ok {
			status = s
		}
		rows = append(rows, []any{name, cell(m["platform"]), enabled, status, first(field(m, "coverage_relationship"), "canonical_source"), cell(m["canonical_parent"]), cell(m["mapped_jobs"])})
	}
	slices.SortStableFunc(rows, func(a, b []any) int { return foldCompare(str(a[0]), str(b[0])) })
	return rows
}

func (p publication) statusRows(run Object, published bool) [][]any {
	status := "unknown"
	switch run["success"] {
	case true:
		status = "success"
	case false:
		status = "failed"
	}
	d := obj(run["diagnostics"])
	summary := obj(d["source_summary"])
	success := valueOr(d, "scan_success", run["success"])
	state := valueOr(d, "publication_status", "unknown")
	if published {
		success, state = true, "published"
	}
	rows := [][]any{
		{"Most Recent Scan Status", status}, {"Scan Success", cell(success)}, {"Publication Status", cell(state)},
		{"Start Time", sheetTimestamp(run["started_at"])}, {"Completion Time", sheetTimestamp(run["completed_at"])},
		{"Runtime Seconds", cell(d["runtime_seconds"])}, {"Companies Checked", cell(run["companies_checked"])}, {"Canonical Sources Checked", cell(run["companies_checked"])},
		{"Complete Sources", cell(summary["complete"])}, {"Incomplete Sources", cell(summary["incomplete"])}, {"Failed Sources", cell(summary["failed"])},
		{"Mapped Child Brands Covered", cell(p.Coverage["mapped_child_brands_covered"])}, {"Total Original Companies Covered", cell(p.Coverage["total_original_companies_covered"])},
		{"Jobs Fetched", cell(run["jobs_fetched"])}, {"Normalized Jobs", cell(d["normalized_jobs"])}, {"Jobs Retained", cell(run["jobs_retained"])},
		{"Final Ranked Jobs", cell(d["ranked_jobs"])}, {"Inserted Count", cell(run["jobs_inserted"])}, {"Updated Count", cell(run["jobs_updated"])}, {"Unchanged Count", cell(run["jobs_unchanged"])},
		{"Missing Counts Advanced", cell(d["missing_incremented"])}, {"Jobs Closed", cell(d["closed"])}, {"Exclusion Counts", cell(run["exclusion_counts"])},
		{"Coverage Report Path", cell(run["coverage_report_path"])}, {"Ranked Artifact Path", cell(run["ranked_artifact_path"])},
	}
	for _, name := range slices.Sorted(maps.Keys(p.Statuses)) {
		rows = append(rows, []any{"Collector Status: " + name, p.Statuses[name]})
	}
	return rows
}

type tabValues map[string][][]any

func (p publication) tabs(data dashboardData, groups map[string]string, cfg Timing, now time.Time, window int) (tabValues, error) {
	values := tabValues{}
	for _, tab := range managedTabs {
		var headers []any
		for _, col := range columns(tab) {
			headers = append(headers, col.title)
		}
		values[tab] = [][]any{headers}
	}
	for _, m := range p.Companies {
		name := field(m, "name", "company")
		if groups[industryKey(name)] == "" {
			return nil, fmt.Errorf("missing industry for %q", name)
		}
	}
	values[companiesTab] = append(values[companiesTab], p.companyRows()...)
	values[statusTab] = append(values[statusTab], p.statusRows(data.Latest, false)...)
	jobs := slices.Clone(data.Jobs)
	slices.SortStableFunc(jobs, compareRows)
	for _, job := range jobs {
		if !contains(field(job, "status"), "", active) {
			continue
		}
		m := maps.Clone(job)
		maps.Copy(m, cfg.posting(job, now))
		posted := m["freshness_band"] == "new" && field(m, postedAt) != ""
		recent := discovered(m, now, window)
		row := jobRow(m)
		if posted || recent {
			values[newJobs] = append(values[newJobs], slices.Concat(row, activity(m, posted, recent)))
		}
		if m["discovery_only"] == true {
			continue
		}
		industry := groups[industryKey(field(m, "company"))]
		if industry == "" {
			return nil, fmt.Errorf("missing industry for %q", field(m, "company"))
		}
		values[activeJobs] = append(values[activeJobs], row)
		values[industry] = append(values[industry], row)
	}
	return values, nil
}

func (v tabValues) formatting(ids map[string]int) []Object {
	var requests []Object
	for _, title := range managedTabs {
		id, n, cols := ids[title], len(v[title]), columns(title)
		area := func(rows, start, end int) Object {
			return Object{"sheetId": id, "startRowIndex": 0, "endRowIndex": rows, "startColumnIndex": start, "endColumnIndex": end}
		}
		format := func(r Object, values Object, field string) Object {
			return Object{"repeatCell": Object{"range": r, "cell": Object{"userEnteredFormat": values}, "fields": "userEnteredFormat." + field}}
		}
		size := func(dimension string, index, pixels int) Object {
			r := Object{"sheetId": id, "dimension": dimension, "startIndex": index, "endIndex": index + 1}
			return Object{"updateDimensionProperties": Object{"range": r, "properties": Object{"pixelSize": pixels}, "fields": "pixelSize"}}
		}
		all := area(n, 0, len(cols))
		requests = append(requests,
			gridUpdate(id, Object{"frozenRowCount": 1}),
			format(area(1, 0, len(cols)), Object{"textFormat": Object{"bold": true}}, "textFormat.bold"),
			Object{"setBasicFilter": Object{"filter": Object{"range": all}}},
			format(all, Object{"verticalAlignment": "TOP"}, "verticalAlignment"),
			size("ROWS", 0, 32))
		for i, c := range cols {
			requests = append(requests, size("COLUMNS", i, c.width))
			if c.wrap {
				requests = append(requests, format(area(n, i, i+1), Object{"wrapStrategy": "WRAP"}, "wrapStrategy"))
			}
		}
	}
	return requests
}
func gridUpdate(id int, properties Object) Object {
	var fields []string
	for _, k := range slices.Sorted(maps.Keys(properties)) {
		fields = append(fields, "gridProperties."+k)
	}
	return Object{"updateSheetProperties": Object{"properties": Object{"sheetId": id, "gridProperties": properties}, "fields": strings.Join(fields, ",")}}
}
