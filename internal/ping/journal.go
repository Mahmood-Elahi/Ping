package ping

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	headerTable  = "dashboard_sync_recovery"
	chunkTable   = "dashboard_sync_recovery_chunks"
	journalChunk = 256 * 1024
	journalLimit = 256 * journalChunk
	maxSnapshot  = 512 << 20
	lease        = 75 * time.Minute
	replayWindow = 96 * time.Hour
)

type publication struct {
	Health    []Object          `json:"source_health"`
	Companies []Object          `json:"companies"`
	Statuses  map[string]string `json:"statuses"`
	Coverage  Object            `json:"coverage"`
}

func (r report) publicationInput(health []Health) publication {
	p := publication{Health: healthPayload(health), Companies: []Object{}, Statuses: map[string]string{}, Coverage: Object{}}
	for _, m := range r.coverage() {
		row := Object{}
		for _, k := range []string{"name", "company", "platform", "enabled", "status", "coverage_relationship", "canonical_parent", "mapped_jobs"} {
			if v, ok := m[k]; ok {
				row[k] = v
			}
		}
		p.Companies = append(p.Companies, row)
	}
	for _, s := range r.Results {
		p.Statuses[s.Target.Name] = s.Status
	}
	for _, k := range []string{"mapped_child_brands_covered", "total_original_companies_covered"} {
		p.Coverage[k] = r.Original[k]
	}
	return p
}

type snapshot struct {
	Version     int         `json:"format_version"`
	Schema      int         `json:"stage_schema_version"`
	Identity    Object      `json:"identity"`
	Plan        syncPlan    `json:"plan"`
	Publication publication `json:"publication"`
}

func rejectSecrets(raw []byte, additional ...string) error {
	for _, key := range []string{"SUPABASE_SERVICE_ROLE_KEY", "SUPABASE_DB_PASSWORD", "DATABASE_URL", "API_KEY", "GOOGLE_API_KEY", "GOOGLE_SERVICE_ACCOUNT_JSON", "LINKEDIN_PASSWORD"} {
		additional = append(additional, os.Getenv(key))
	}
	if re(`-----BEGIN [A-Z ]*PRIVATE KEY-----`).Match(raw) {
		return fmt.Errorf("key material in synchronization input")
	}
	for _, secret := range additional {
		if len(secret) >= 8 {
			quoted := compact(secret)
			if bytes.Contains(raw, []byte(quoted[1:len(quoted)-1])) {
				return fmt.Errorf("credential in synchronization input")
			}
		}
	}
	return nil
}

func encodeSnapshot(s snapshot, secret string) ([]byte, error) {
	raw := []byte(compact(s))
	if len(raw) > maxSnapshot {
		return nil, fmt.Errorf("oversized synchronization input")
	}
	if err := rejectSecrets(raw, secret); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	writer, err := gzip.NewWriterLevel(&out, 3)
	if err != nil {
		return nil, err
	}
	if _, err = writer.Write(raw); err != nil {
		return nil, err
	}
	if err = writer.Close(); err != nil {
		return nil, err
	}
	if out.Len() > journalLimit {
		return nil, fmt.Errorf("oversized synchronization journal")
	}
	return out.Bytes(), nil
}
func decodeSnapshot(b []byte, checksum, id string, identity Object) (snapshot, error) {
	invalid := errors.New("invalid or incompatible synchronization input")
	if len(b) > journalLimit || digest(string(b)) != checksum {
		return snapshot{}, invalid
	}
	reader, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return snapshot{}, invalid
	}
	defer reader.Close()
	raw, err := io.ReadAll(io.LimitReader(reader, maxSnapshot+1))
	if err != nil || len(raw) > maxSnapshot || rejectSecrets(raw) != nil {
		return snapshot{}, invalid
	}
	var s snapshot
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if decoder.Decode(&s) != nil || decoder.Decode(new(any)) != io.EOF || s.Version != 1 || s.Schema != 1 || s.Identity == nil || compact(s.Identity) != compact(identity) || s.Plan.ID != id {
		return snapshot{}, invalid
	}
	if err := s.Plan.validate(); err != nil {
		return snapshot{}, invalid
	}
	p := s.Publication
	if p.Health == nil || p.Companies == nil || p.Statuses == nil || p.Coverage == nil {
		return snapshot{}, invalid
	}
	for _, h := range p.Health {
		if field(h, "source_key") == "" || field(h, "company") == "" || integer(h["consecutive_transient_failures"]) < 0 {
			return snapshot{}, invalid
		}
	}
	return s, nil
}

type journal struct {
	*store
	token string
}

func (j journal) idle(ctx context.Context) error {
	rows, err := j.table(ctx, "GET", headerTable, url.Values{"select": {"scan_id"}, "status": {"neq.complete"}, "limit": {"1"}}, nil)
	if err != nil {
		return err
	}
	if len(rows) != 0 {
		return fmt.Errorf("previous private synchronization journal requires recovery")
	}
	return nil
}
func (j journal) transition(ctx context.Context, id, from string, data Object) error {
	rows, err := j.table(ctx, "PATCH", headerTable, url.Values{"scan_id": {"eq." + id}, "status": {"eq." + from}, "writer_token": {"eq." + j.token}, "select": {"scan_id"}}, data)
	if err != nil {
		return err
	}
	if len(rows) != 1 || rows[0]["scan_id"] != id {
		return fmt.Errorf("synchronization writer or state changed")
	}
	return nil
}
func (j journal) freeze(ctx context.Context, s snapshot, run string) error {
	id := s.Plan.ID
	b, err := encodeSnapshot(s, j.key)
	if err != nil {
		return err
	}
	checksum := digest(string(b))
	if _, err = decodeSnapshot(b, checksum, id, s.Identity); err != nil {
		return err
	}
	if !re(`^\d{1,20}$`).MatchString(run) {
		return fmt.Errorf("original workflow run ID required")
	}
	count := (len(b) + journalChunk - 1) / journalChunk
	_, err = j.table(ctx, "POST", headerTable, nil, Object{"scan_id": id, "format_version": 1, "payload_sha256": checksum,
		"chunk_count": count, "original_workflow_run": run, "writer_token": j.token, "lease_until": iso(j.clock().Add(lease))})
	if err != nil {
		return err
	}
	for n := range count {
		part := b[n*journalChunk : min(len(b), (n+1)*journalChunk)]
		if _, err = j.table(ctx, "POST", chunkTable, url.Values{"select": {"chunk_number"}}, Object{
			"scan_id": id, "chunk_number": n, "payload": base64.StdEncoding.EncodeToString(part)}); err != nil {
			return err
		}
	}
	stored, err := j.read(ctx, id, count)
	if err != nil {
		return err
	}
	if !bytes.Equal(stored, b) {
		return fmt.Errorf("synchronization journal read-back mismatch")
	}
	return j.transition(ctx, id, "uploading", Object{"status": "pending"})
}
func (j journal) read(ctx context.Context, id string, count int) ([]byte, error) {
	if count < 1 || count > 256 {
		return nil, fmt.Errorf("invalid journal chunk count")
	}
	var b bytes.Buffer
	for offset := 0; offset < count; offset += 8 {
		n := min(count-offset, 8)
		rows, err := j.table(ctx, "GET", chunkTable, url.Values{"select": {"chunk_number,payload"}, "scan_id": {"eq." + id},
			"order": {"chunk_number.asc"}, "offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(n)}}, nil)
		if err != nil {
			return nil, err
		}
		if len(rows) != n {
			return nil, fmt.Errorf("missing synchronization chunks")
		}
		for i, row := range rows {
			data, ok := row["payload"].(string)
			part, err := base64.StdEncoding.Strict().DecodeString(data)
			if !ok || err != nil || strings.ContainsAny(data, "\n\r") || integer(row["chunk_number"]) != offset+i || len(part) == 0 || len(part) > journalChunk || i+offset < count-1 && len(part) != journalChunk {
				return nil, fmt.Errorf("invalid journal chunk")
			}
			b.Write(part)
		}
	}
	return b.Bytes(), nil
}

var scanIDPattern = re(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (j journal) load(ctx context.Context, id string, identity Object) (snapshot, error) {
	if !scanIDPattern.MatchString(id) {
		return snapshot{}, fmt.Errorf("invalid scan ID")
	}
	rows, err := j.table(ctx, "GET", headerTable, url.Values{"select": {"status,format_version,payload_sha256,chunk_count,created_at"}, "scan_id": {"eq." + id}}, nil)
	if err != nil {
		return snapshot{}, err
	}
	if len(rows) != 1 || rows[0]["status"] != "pending" || integer(rows[0]["format_version"]) != 1 {
		return snapshot{}, fmt.Errorf("no compatible pending synchronization")
	}
	header := rows[0]
	now := j.clock()
	created, err := referenceTime(field(header, "created_at"))
	if err != nil || now.Before(created) || now.Sub(created) >= replayWindow {
		return snapshot{}, fmt.Errorf("synchronization replay window expired")
	}
	rows, err = j.table(ctx, "PATCH", headerTable, url.Values{"select": {"scan_id"}, "scan_id": {"eq." + id}, "status": {"eq.pending"},
		"or": {"(lease_until.is.null,lease_until.lt." + iso(now) + ")"}}, Object{"writer_token": j.token, "lease_until": iso(now.Add(lease))})
	if err != nil {
		return snapshot{}, err
	}
	if len(rows) != 1 || rows[0]["scan_id"] != id {
		return snapshot{}, fmt.Errorf("another writer holds the journal")
	}
	b, err := j.read(ctx, id, integer(header["chunk_count"]))
	var s snapshot
	if err == nil {
		s, err = decodeSnapshot(b, field(header, "payload_sha256"), id, identity)
	}
	if err != nil {
		return snapshot{}, errors.Join(err, j.release(ctx, id))
	}
	return s, nil
}
func (j journal) release(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return j.transition(ctx, id, "pending", Object{"writer_token": nil, "lease_until": nil})
}
func (j journal) complete(ctx context.Context, id string) error {
	return j.transition(ctx, id, "pending", Object{"status": "complete", "completed_at": iso(j.clock()), "writer_token": nil, "lease_until": nil})
}
