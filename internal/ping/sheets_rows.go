package ping

import (
	"encoding/json"
	"fmt"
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
