package ping

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Retention struct {
	MaxAge      int  `json:"max_job_age_days"`
	DropStale   bool `json:"drop_stale"`
	RemovedDays int  `json:"removed_job_retention_days"`
	HistoryDays int  `json:"sync_history_retention_days"`
}

type Timing struct {
	Freshness struct {
		New    int `json:"new_hours"`
		Fresh  int `json:"fresh_days"`
		Normal int `json:"normal_days"`
		Aging  int `json:"aging_days"`
	} `json:"freshness"`
	Urgency struct {
		Apply  int            `json:"apply_now_deadline_days"`
		High   int            `json:"high_deadline_days"`
		New    int            `json:"newly_seen_high_hours"`
		Low    int            `json:"low_after_days"`
		Scores map[string]int `json:"scores"`
	} `json:"urgency"`
	Removal struct {
		Scans int `json:"consecutive_complete_scans"`
	} `json:"removal"`
	Retention Retention `json:"retention"`
}

var urgencyBands = []string{"apply_now", "high", "normal", "low", "closed"}
var freshnessBands = []string{"new", "fresh", "normal", "aging", "stale"}

func LoadTiming(path string) (Timing, error) {
	var c Timing
	data, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	var root Object
	if err := yaml.Unmarshal(data, &root); err != nil {
		return c, err
	}
	buf, err := json.Marshal(root)
	if err != nil {
		return c, err
	}
	decoder := json.NewDecoder(bytes.NewReader(buf))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&c); err != nil {
		return c, err
	}
	// Require the full tree, including zero-valued and false settings.
	if _, ok := at(root, "retention.drop_stale").(bool); !ok {
		return c, fmt.Errorf("retention.drop_stale must be boolean")
	}
	for _, section := range []string{"freshness", "urgency", "removal", "retention", "urgency.scores"} {
		for k, x := range obj(at(root, section)) {
			if k == "drop_stale" || k == "scores" {
				continue
			}
			n, ok := x.(int)
			allowZero := section == "urgency.scores" || contains(k, "apply_now_deadline_days", "removed_job_retention_days")
			if !ok || n < 0 || n == 0 && !allowZero || n > 1000000 {
				return c, fmt.Errorf("invalid %s.%s", section, k)
			}
		}
	}
	f, u, r := c.Freshness, c.Urgency, c.Retention
	if !(f.New > 0 && f.New < f.Fresh*24 && f.Fresh < f.Normal && f.Normal < f.Aging) {
		return c, fmt.Errorf("freshness thresholds must be positive and strictly increasing")
	}
	if at(root, "urgency.apply_now_deadline_days") == nil || u.Apply >= u.High || u.New <= 0 || u.Low <= 0 || len(u.Scores) != 5 {
		return c, fmt.Errorf("invalid urgency thresholds")
	}
	for _, band := range urgencyBands {
		if n, ok := u.Scores[band]; !ok || n < 0 || n > 100 {
			return c, fmt.Errorf("invalid urgency score %q", band)
		}
	}
	if c.Removal.Scans < 2 || r.HistoryDays < 1 || r.MaxAge < 1 || at(root, "retention.removed_job_retention_days") == nil {
		return c, fmt.Errorf("invalid removal or retention policy")
	}
	return c, nil
}

func unverifiedPosting(m Object) bool {
	basis, ok := m["posting_date_basis"]
	if !ok {
		basis = at(m, "raw_data.posting_date_basis")
	}
	platform, _, _ := strings.Cut(field(m, "source_platform", "source"), ":")
	return basis == "unverified" || basis == nil && platform == "lever"
}

var storedDate = re(`^\d{4}-\d{2}-\d{2}(?:[T ](?:[01]\d|2[0-3]):[0-5]\d(?::[0-5]\d(?:\.\d+)?)?(?:Z|[+-](?:0\d|1[0-5])(?::?[0-5]\d)?))?$`)

func trustedPosting(m Object) time.Time {
	if m["posting_date_unverified"] == true || unverifiedPosting(m) {
		return time.Time{}
	}
	s, _ := m[postedAt].(string)
	s = strings.Trim(s, " ")
	if !storedDate.MatchString(s) {
		return time.Time{}
	}
	return parseTime(s)
}
func dateErrors(v any) bool {
	switch list := v.(type) {
	case []string:
		for _, s := range list {
			if strings.HasPrefix(s, postedAt+":") {
				return true
			}
		}
	case []any:
		for _, x := range list {
			if strings.HasPrefix(str(x), postedAt+":") || field(x, "field") == postedAt && contains(field(x, "reason"), "unparseable", "future_date") {
				return true
			}
		}
	}
	return false
}

// A conflicting timestamp cannot be replaced by weaker first-seen evidence.
func ageDays(m Object, now time.Time) (float64, bool) {
	var t time.Time
	if m[postedAt] != nil {
		t = trustedPosting(m)
	} else {
		if m["posting_date_unverified"] == true || dateErrors(m["date_parse_errors"]) {
			return 0, false
		}
		t = parseTime(field(m, "first_seen_at"))
	}
	if t.IsZero() || t.After(now) {
		return 0, false
	}
	return elapsedHours(t, now) / 24, true
}
func (r Retention) persist(m Object, now time.Time) bool {
	age, ok := ageDays(m, now)
	return !ok || age <= float64(r.MaxAge)
}
func discovered(m Object, now time.Time, days int) bool {
	if !contains(field(m, "first_seen_basis"), "", "observed_at_scan") {
		return false
	}
	t, err := referenceTime(field(m, "first_seen_at"))
	return err == nil && !t.After(now) && elapsedHours(t, now) <= float64(days)*24
}
func (r Retention) current(m Object, now time.Time, recent bool) bool {
	if m["lifecycle_status"] == "removed" || m["status"] == "closed" || m["is_active"] == false || m["urgency_band"] == "closed" {
		return false
	}
	if r.DropStale && !recent && m["freshness_band"] == "stale" {
		return false
	}
	return r.persist(m, now)
}
func (r Retention) pruneReason(m Object, now time.Time) string {
	if m["lifecycle_status"] == "removed" && m["status"] == "closed" {
		removed := parseTime(field(m, "removed_at"))
		if removed.IsZero() || elapsedHours(removed, now) >= float64(r.RemovedDays)*24 {
			return "removed_closed"
		}
	}
	if !r.persist(m, now) {
		return "over_60_days"
	}
	return ""
}
