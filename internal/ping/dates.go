package ping

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

func timestamp(t time.Time) string {
	t = t.UTC().Truncate(time.Microsecond)
	if t.Nanosecond() == 0 {
		return t.Format(time.RFC3339)
	}
	return t.Format("2006-01-02T15:04:05.000000Z")
}

// Accept calendar dates and timestamps with explicit offsets. A local
// datetime without a zone cannot safely be compared across sources.
func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if len(s) == 10 {
		t, err := time.Parse(time.DateOnly, s)
		if err == nil && t.Year() > 0 {
			return t
		}
		return time.Time{}
	}
	if len(s) < 17 {
		return time.Time{}
	}
	if s[10] == ' ' {
		s = s[:10] + "T" + s[11:]
	}
	if strings.HasSuffix(s, "z") {
		s = s[:len(s)-1] + "Z"
	}
	if i := strings.LastIndexAny(s, "+-"); i > 10 {
		switch len(s) - i {
		case 3:
			s += ":00"
		case 5:
			s = s[:i+3] + ":" + s[i+3:]
		}
	}
	if len(s) > 16 && s[16] != ':' {
		s = s[:16] + ":00" + s[16:]
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || t.Year() < 1 {
		return time.Time{}
	}
	_, offset := t.Zone()
	if offset <= -86400 || offset >= 86400 {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}

func referenceTime(s string) (time.Time, error) {
	t := parseTime(s)
	if t.IsZero() || len(strings.TrimSpace(s)) <= 10 {
		return time.Time{}, fmt.Errorf("reference time must be an ISO-8601 timestamp with an offset")
	}
	return t, nil
}

var datePrefix = re(`(?i)^(?:date\s+posted|posted(?:\s+on)?|published|application\s+deadline|closing\s+date|deadline)\s*:?\s*`)
var boundedDays = re(`(?i)^(\d{1,4})\+\s+days?\s+ago$`)
var relativeDays = re(`(?i)^(\d+)\s+days?\s+ago$`)

func sourceDate(value any, asOf time.Time) string {
	switch v := value.(type) {
	case int, int64, float64, json.Number:
		n, err := strconv.ParseFloat(fmt.Sprint(v), 64)
		if err != nil || !(n > 0) {
			return ""
		}
		if n > 1e10 {
			n /= 1000
		}
		if n >= 253402300800 {
			return ""
		}
		secs, frac := math.Modf(n)
		return timestamp(time.Unix(int64(secs), int64(math.RoundToEven(frac*1e6))*1000))
	case time.Time:
		return timestamp(v)
	case string:
		text := datePrefix.ReplaceAllString(clean(v), "")
		days := -1
		switch strings.ToLower(text) {
		case "today":
			days = 0
		case "yesterday":
			days = 1
		default:
			if m := relativeDays.FindStringSubmatch(text); m != nil {
				days = number(m[1])
			}
			if m := boundedDays.FindStringSubmatch(text); m != nil {
				days = number(m[1])
			}
		}
		if days >= 0 && days < 3652059 {
			d := asOf.UTC().AddDate(0, 0, -days)
			if d.Year() >= 1 {
				return d.Format(time.DateOnly)
			}
			return ""
		}
		if t := parseTime(text); !t.IsZero() {
			if len(text) == 10 {
				return text
			}
			return timestamp(t)
		}
		for _, layout := range []string{"January 2, 2006", "Jan 2, 2006", "1/2/2006"} {
			if t, err := time.Parse(layout, text); err == nil && t.Year() > 0 {
				return t.Format(time.DateOnly)
			}
		}
	}
	return ""
}

const postedAt = "source_posted_at"
const closesAt = "source_closes_at"

var postedKeys = []string{"dateposted", "postedat", "posteddate", "postedon", "publishedat", "publisheddate", "publicationdate", "sourcepostedat", "firstpublished", "postingdate", "publishedon"}
var deadlineKeys = []string{"applicationclose", "applicationclosedate", "applicationdeadline", "applicationdeadlineat", "closingdate", "deadline", "deadlineat", "sourceclosesat"}

type dateEvidence struct {
	value, status string
	failures      []Object
}

func extractDate(job Object, kind string, asOf time.Time) dateEvidence {
	fields, keys := []string{postedAt, "date_posted"}, postedKeys
	if kind == closesAt {
		fields, keys = []string{closesAt, "source_deadline_at"}, deadlineKeys
	}
	var candidates []any
	for _, k := range fields {
		if v := job[k]; v != nil && v != "" {
			candidates = append(candidates, v)
		}
	}
	type candidate struct {
		order string
		value any
	}
	var nested []candidate
	walkMetadata(job["raw_metadata"], func(path, k string, v any) {
		if !contains(k, keys...) || obj(v) != nil || array(v) != nil || v == nil || v == "" {
			return
		}
		order := "1"
		if contains(k, "sourcepostedat", "sourceclosesat") {
			order = "0"
		}
		nested = append(nested, candidate{order + fold(path), v})
	})
	slices.SortStableFunc(nested, func(a, b candidate) int { return strings.Compare(a.order, b.order) })
	for _, c := range nested {
		candidates = append(candidates, c.value)
	}
	result := dateEvidence{status: "missing", failures: []Object{}}
	if len(candidates) == 0 {
		return result
	}
	result.status = "malformed"
	for _, v := range candidates {
		if kind == postedAt && boundedDays.MatchString(datePrefix.ReplaceAllString(clean(str(v)), "")) {
			// "30+ days" is a lower bound, never a claimed posting date.
			result.status = "approximate"
			continue
		}
		date := sourceDate(v, asOf)
		reason := ""
		switch {
		case date == "":
			reason = "unparseable"
		case kind == postedAt && parseTime(date).After(asOf):
			reason = "future_date"
		default:
			result.value, result.status = date, "parsed"
			if matches(`(?:today|yesterday|\d+\s+days?\s+ago)$`, str(v)) {
				result.status = "relative"
			}
			return result
		}
		text := []rune(clean(fmt.Sprint(v)))
		result.failures = append(result.failures, Object{"field": kind, "reason": reason, "value": string(text[:min(len(text), 120)])})
	}
	return result
}
func descriptionDeadline(s string, asOf time.Time) string {
	return sourceDate(capture(`(?i)\b(?:application\s+deadline|closing\s+date|applications?\s+close)\b\s*(?:is|on|:|-)?\s*(\d{4}-\d{2}-\d{2}|[A-Z][a-z]+\s+\d{1,2},\s+\d{4}|\d{1,2}/\d{1,2}/\d{4})`, s), asOf)
}
func explicitlyClosed(m Object) bool {
	closed := false
	walkMetadata(m["raw_metadata"], func(_, key string, v any) {
		if contains(key, "isactive", "active") && v == false || contains(key, "status", "jobstatus", "postingstatus") && contains(fold(str(v)), "closed", "expired", "inactive", "removed", "filled") {
			closed = true
		}
	})
	return closed
}
func elapsedHours(start, end time.Time) float64 {
	return float64(end.UnixMicro()-start.UnixMicro()) / 3.6e9
}

func deadlineHours(value any, asOf time.Time) (float64, bool) {
	date := sourceDate(value, asOf)
	if date == "" {
		return 0, false
	}
	if len(date) == 10 {
		asOf = asOf.UTC().Truncate(24 * time.Hour)
	}
	return elapsedHours(asOf, parseTime(date)), true
}
