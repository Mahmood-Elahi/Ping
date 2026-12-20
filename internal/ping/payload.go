package ping

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Existing database ledgers use UUIDv5. The name is the UTC timestamp with
// a numeric offset for scans and the exact logical scope for durable sessions.
const scanNamespace = "fe27c6e0-e7a3-4d18-8e57-554e117f56c6"

func formatUUID(b []byte, version byte) string {
	b[6] = (b[6] & 15) | (version << 4)
	b[8] = (b[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
func uuid5(namespace, name string) string {
	ns, err := hex.DecodeString(strings.ReplaceAll(namespace, "-", ""))
	if err != nil || len(ns) != 16 {
		return ""
	}
	sum := sha1.Sum(append(ns, []byte(name)...))
	return formatUUID(sum[:], 5)
}
func uuid4() string {
	var id [16]byte
	rand.Read(id[:])
	return formatUUID(id[:], 4)
}

func iso(t time.Time) string { return strings.TrimSuffix(timestamp(t), "Z") + "+00:00" }
func normalizedTimestamp(v any) string {
	s := str(v)
	if s == "" {
		return ""
	}
	if re(`^\d+$`).MatchString(s) {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return ""
		}
		if n == 0 {
			return iso(time.Unix(0, 0))
		}
		s = sourceDate(n, time.Time{})
	}
	if re(`^\d{4}-\d\d-\d\d[T ]\d\d:\d\d(:\d\d(\.\d+)?)?$`).MatchString(s) {
		s += "Z"
	}
	if t := parseTime(s); !t.IsZero() {
		return iso(t)
	}
	return ""
}

// Preserve the legacy decimal representation in payload hashes and byte
// counts. A stored 1.0 and a stored 1 have distinct canonical JSON bytes.
func decimal(f float64) json.Number {
	format := byte('f')
	if a := math.Abs(f); a != 0 && (a < 1e-4 || a >= 1e16) {
		format = 'e'
	}
	s := strconv.FormatFloat(f, format, -1, 64)
	if !strings.ContainsAny(s, ".e") {
		s += ".0"
	}
	return json.Number(s)
}
func trackedPayload(m Object, seen time.Time) (Object, error) {
	j, err := identityJob(m)
	if err != nil {
		return nil, err
	}
	key, err := j.Key()
	if err != nil {
		return nil, err
	}
	scope, err := scopeKey(j.Company, j.Scope)
	if err != nil {
		return nil, err
	}
	state := first(field(m, "lifecycle_status"), active)
	source, _, _ := strings.Cut(first(j.Source, "company_careers"), ":")
	raw := Object{}
	brands := stringList(m["child_brands"])
	if len(brands) == 0 {
		brands = stringList(j.Raw["child_brands"])
	}
	if len(brands) > 0 {
		raw["child_brands"] = brands
	}
	if basis := field(m, "posting_date_basis"); contains(basis, "absolute", "relative", "reposted", "unverified") {
		raw["posting_date_basis"] = basis
	}
	payload := Object{"source_key": key, "provider_source_key": j.ProviderKey(), "company": j.Company,
		"source_scope": j.Scope, "source_scope_key": scope, "title": j.Title, "location": null(j.Location),
		"department": null(strings.Join(stringList(m["departments"]), "; ")), "apply_url": null(j.URL), "source_url": null(j.URL),
		"source_platform": source, "primary_category": nil, "relevance_score": max(0, number(field(m, "relevance_score", "score"))),
		"source_updated_at": null(normalizedTimestamp(m["updated_at"])),
		"first_seen_at":     first(normalizedTimestamp(m["first_seen_at"]), iso(seen)),
		"last_seen_at":      first(normalizedTimestamp(m["last_seen_at"]), iso(seen)),
		"first_seen_basis":  first(field(m, "first_seen_basis"), observed),
		closesAt:            null(field(m, closesAt, "source_deadline_at")), "removed_at": null(normalizedTimestamp(m["removed_at"])),
		"status": active, "lifecycle_status": state, "missing_successful_runs": max(0, number(m["missing_scan_count"])),
		"urgency_score": max(0, number(m["urgency_score"])), "is_ranked_output": m["is_ranked_output"] != false, "raw_data": raw}
	if state == removed {
		payload["status"] = "closed"
	}
	for _, k := range []string{"relevance_band", "location_status", postedAt, "freshness_age_source", "freshness_band", "urgency_band"} {
		payload[k] = null(field(m, k))
	}
	for _, k := range []string{"matched_categories", "positive_signals", "negative_signals", "urgency_reasons", "date_parse_errors"} {
		payload[k] = stringList(m[k])
	}
	if cats := payload["matched_categories"].([]string); len(cats) > 0 {
		payload["primary_category"] = cats[0]
	}
	for _, k := range []string{"age_days", "first_seen_age_hours", "deadline_days_remaining"} {
		payload[k] = nil
		if text := field(m, k); text != "" {
			n, err := strconv.ParseFloat(text, 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				return nil, fmt.Errorf("invalid %s in persistence payload", k)
			}
			payload[k] = decimal(n)
		}
	}
	return payload, nil
}
func stageRow(payload Object) Object {
	row := Object{}
	for k, v := range payload {
		if v == nil {
			continue
		}
		if contains(k, "matched_categories", "positive_signals", "negative_signals", "urgency_reasons", "date_parse_errors", "raw_data") && contains(compact(v), "[]", "{}") {
			continue
		}
		row[k] = v
	}
	return row
}

type payloadChunk struct {
	rows  []Object
	bytes int
}

func chunks(rows []Object, maxRows, maxBytes int) ([]payloadChunk, error) {
	if maxRows < 1 || maxBytes < 2 {
		return nil, fmt.Errorf("invalid staging bounds")
	}
	var out []payloadChunk
	chunk := payloadChunk{bytes: 2}
	for _, row := range rows {
		size := len(compact(row))
		if size+2 > maxBytes {
			return nil, fmt.Errorf("single job exceeds staging byte limit")
		}
		if len(chunk.rows) > 0 && (len(chunk.rows) >= maxRows || chunk.bytes+1+size > maxBytes) {
			out = append(out, chunk)
			chunk = payloadChunk{bytes: 2}
		}
		if len(chunk.rows) > 0 {
			chunk.bytes++
		}
		chunk.rows = append(chunk.rows, row)
		chunk.bytes += size
	}
	if len(chunk.rows) > 0 {
		out = append(out, chunk)
	}
	return out, nil
}
