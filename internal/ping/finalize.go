package ping

import (
	"errors"
	"strings"
	"time"
)

const (
	healthy         = "healthy"
	degraded        = "hydration_degraded"
	discovery       = "healthy_discovery_only"
	identityFailure = "identity_failure"
	malformed       = "malformed_collection"
	badRecords      = "malformed_records"
	changed         = "collection_changed"
	safety          = "safety_limit_reached"
	unproven        = "pagination_unproven"
	contradiction   = "terminal_contradiction"
	temporary       = "temporary_unexpected_response"
	totalMissing    = "authoritative_total_not_reached"
)

var (
	errIdentity  = errors.New(identityFailure)
	errSchema    = errors.New(malformed)
	errRecord    = errors.New(badRecords)
	errMutation  = errors.New(changed)
	errLimit     = errors.New(safety)
	errLoop      = errors.New("pagination_loop")
	errConflict  = errors.New(contradiction)
	errUnproven  = errors.New(unproven)
	errTransient = errors.New(temporary)
	errHold      = errors.New("rate_limit_wait")
	errPause     = errors.New("rate_limit_backpressure")
)

type InventoryItem struct {
	ID     string `json:"item_id"`
	Source string `json:"source"`
}
type Failure struct {
	ID        string `json:"item_id"`
	Reason    string `json:"reason"`
	Stage     string `json:"stage"`
	Retryable bool   `json:"retryable"`
	Outcome   string `json:"outcome"`
}

// Evidence is specific to one traversal. A restart must discard it in full.
type Evidence struct {
	PageCount      *int     `json:"page_count"`
	ResultCount    *int     `json:"result_count"`
	EndIndex       *int     `json:"end_index"`
	Coupled        bool     `json:"detail_requests_coupled"`
	Diagnostics    []Object `json:"pagination_evidence_diagnostics"`
	Identity       string   `json:"source_identity_status"`
	Approved       *bool    `json:"host_remained_approved"`
	OriginalURL    string   `json:"original_configured_url"`
	FinalURL       string   `json:"final_url"`
	FinalHost      string   `json:"final_host"`
	Redirects      int      `json:"redirect_count"`
	PagesRequested int      `json:"pages_requested"`
	PagesCompleted int      `json:"pages_completed"`
	Total          *int     `json:"total_available"`
	Declared       bool     `json:"authoritative_total_present"`
	Accounted      *int     `json:"terminal_accounted_items,omitempty"`
	Terminal       string   `json:"terminal_evidence_type"`
	Value          any      `json:"terminal_evidence_value"`
	Atomic         bool     `json:"complete_collection_response"`
	TerminalPage   bool     `json:"terminal_page_observed"`
	More           *bool    `json:"has_more"`
	NextURL        *bool    `json:"next_url_present"`
	NextCursor     *bool    `json:"next_cursor_present"`
	NextPage       *int     `json:"next_page"`
	Disabled       bool     `json:"disabled_next_control"`
	FinalPage      bool     `json:"explicit_final_page"`
	Conflict       bool     `json:"pagination_evidence_conflicting"`
	Malformed      bool     `json:"pagination_evidence_malformed"`
	Changed        bool     `json:"collection_changed_during_scan"`
	Limited        bool     `json:"safety_limit_reached"`
	Rejected       int      `json:"rejected_record_count"`
	Stop           string   `json:"stop_reason"`
	ScopeUnproven  bool     `json:"scope_unproven,omitempty"`
	Repeated       bool     `json:"repeated_page,omitempty"`
	Truncated      bool     `json:"response_truncated,omitempty"`
}
type Result struct {
	pcsx                                             [2]Object
	lastStage, lastMethod                            string
	lastPosition                                     Object
	studentReasons                                   []string        // one decision per normalized job, before the optional output cap
	PostResponses, PostFailures, Post429, PostErrors int             `json:"-"`
	Target                                           Target          `json:"-"`
	Jobs                                             []Job           `json:"-"`
	Matches                                          []Job           `json:"-"`
	Inventory                                        []InventoryItem `json:"-"`
	Failures                                         []Failure       `json:"-"`
	Evidence
	Requests          int            `json:"requests_started"`
	Actions           int            `json:"actions_consumed,omitempty"`
	Posts             int            `json:"listing_posts"`
	Restarts          int            `json:"collection_restart_count"`
	RetryAt           *time.Time     `json:"provider_retry_at"`
	Status            string         `json:"status"`
	State             string         `json:"scan_state"`
	Health            string         `json:"source_health_code"`
	Reason            string         `json:"scan_completeness_reason"`
	Authority         string         `json:"result_authority"`
	Mode              string         `json:"crawl_mode"`
	Complete          bool           `json:"scan_complete"`
	InventoryComplete bool           `json:"inventory_complete"`
	Usable            bool           `json:"positive_inventory_usable"`
	Hydrated          bool           `json:"hydration_complete"`
	Unreadable        int            `json:"unreadable_items"`
	RejectedItems     int            `json:"rejected_items"`
	Exclusions        map[string]int `json:"exclusion_counts"`
	ErrorType         string         `json:"error_type,omitempty"`
	HTTPStatus        int            `json:"http_status,omitempty"`
	Invoked           bool           `json:"-"`
}

func ptr[T any](x T) *T { return &x }
func yes(v *bool) bool  { return v != nil && *v }
func no(v *bool) bool   { return v != nil && !*v }
func (e *Evidence) total(n int) error {
	if n < 0 {
		return errSchema
	}
	if e.Total != nil && *e.Total != n {
		return errMutation
	}
	e.Total = ptr(n)
	e.Declared = true
	return nil
}
func (e *Evidence) verified() { e.Identity = "validated" }
func (e *Evidence) atomic() {
	e.Atomic = true
	e.Terminal = "complete_collection_response"
	e.Stop = e.Terminal
	e.Value = e.Terminal
}
func (e *Evidence) end(reason string) {
	e.TerminalPage = true
	e.Terminal = "terminal_page"
	e.Stop = reason
	e.Value = reason
}
func (e Evidence) continuing() bool {
	return yes(e.More) || yes(e.NextURL) || yes(e.NextCursor) || e.NextPage != nil
}
func (e Evidence) validated() bool {
	return !no(e.Approved) && contains(e.Identity, "verified", "validated") && !e.ScopeUnproven
}
func (e Evidence) check(n, hydrated, unreadable, rejected int) string {
	if no(e.Approved) || e.Identity == "failed" {
		return identityFailure
	}
	if e.Changed {
		return changed
	}
	if e.Malformed || e.Accounted != nil && *e.Accounted < n {
		return malformed
	}
	if e.Conflict {
		return contradiction
	}
	if e.Repeated {
		return "pagination_loop"
	}
	if e.Truncated {
		return safety
	}
	if rejected != 0 || e.Rejected != 0 || n != hydrated+unreadable {
		return badRecords
	}
	if e.continuing() {
		return contradiction
	}
	if e.Declared {
		if e.Total == nil || *e.Total < 0 {
			return malformed
		}
		raw := n
		if e.Accounted != nil {
			raw = *e.Accounted
		}
		if *e.Total != raw {
			return totalMissing
		}
	}
	if !e.validated() {
		return identityFailure
	}
	if n == 0 && !(e.Declared && *e.Total == 0 || e.Atomic || e.TerminalPage && e.Terminal != "") {
		return "unproven_empty"
	}
	if !e.Declared && (e.Terminal == "" || e.Terminal == "authoritative_total" || !(e.TerminalPage || e.Atomic || no(e.More) || no(e.NextCursor) || no(e.NextURL) || e.Disabled || e.FinalPage)) {
		return unproven
	}
	if e.Limited {
		return safety
	}
	if unreadable != 0 {
		return degraded
	}
	return healthy
}

// No adapter can grant absence. Recheck all negative observations at the point of use.
func (r Result) Authoritative() bool {
	return r.Target.SourceActivation == "active" && r.Target.InventoryAuthority == "authoritative" &&
		r.Mode == "full_authoritative" && r.Authority == "authoritative_inventory" &&
		contains(r.Status, "fetched", "fetched_no_matching_roles") && r.State == "complete" && r.Complete && r.InventoryComplete &&
		contains(r.Health, healthy, degraded) && r.Health == r.check(len(r.Inventory), len(r.Jobs), r.Unreadable, r.RejectedItems)
}

func (r *Result) account() error {
	listed := map[InventoryItem]bool{}
	explicit := len(r.Inventory) > 0
	for _, it := range r.Inventory {
		it.Source = fold(it.Source)
		if it.Source == "" || !genuine(it.ID) || listed[it] {
			return errSchema
		}
		listed[it] = true
	}
	seen := map[InventoryItem]bool{}
	for i := range r.Jobs {
		j := &r.Jobs[i]
		if fold(j.Company) != fold(r.Target.Name) || !contains(j.Scope, "", "default", r.Target.SourceScope) {
			return errIdentity
		}
		j.Scope = r.Target.SourceScope
		if strings.TrimSpace(j.Title) == "" || !genuine(j.ID) || strings.TrimSpace(j.Source) == "" || !HTTPS(j.URL) {
			return errRecord
		}
		if _, err := j.Key(); err != nil {
			return errIdentity
		}
		it := InventoryItem{j.ID, fold(j.Source)}
		if seen[it] || explicit && !listed[it] {
			return errSchema
		}
		seen[it] = true
		if explicit {
			delete(listed, it)
		} else {
			r.Inventory = append(r.Inventory, it)
		}
	}
	missing := map[string]int{}
	for it := range listed {
		missing[it.ID]++
	}
	r.Unreadable = 0
	r.RejectedItems = 0
	for _, f := range r.Failures {
		if missing[f.ID] == 0 {
			return errSchema
		}
		missing[f.ID]--
		if f.Outcome == "unreadable" {
			r.Unreadable++
		} else {
			r.RejectedItems++
		}
	}
	if len(r.Jobs)+len(r.Failures) != len(r.Inventory) {
		return errSchema
	}
	return nil
}

func (r *Result) finalize(err error) {
	r.Authority = "incomplete"
	r.Mode = first(r.Mode, "full_authoritative")
	r.Complete = false
	r.InventoryComplete = false
	r.Usable = false
	r.State = "incomplete"
	r.Status = "fetched_no_matching_roles"
	if len(r.Matches) > 0 {
		r.Status = "fetched"
	}
	if e := r.account(); e != nil {
		err = e
	}
	r.Hydrated = r.Unreadable+r.RejectedItems == 0
	code := r.check(len(r.Inventory), len(r.Jobs), r.Unreadable, r.RejectedItems)
	if err != nil {
		code = err.Error()
		switch err {
		case errLimit:
			if codeBefore := r.check(len(r.Inventory), len(r.Jobs), r.Unreadable, r.RejectedItems); codeBefore == totalMissing {
				code = codeBefore
			}
			r.Limited = true
		case errMutation:
			r.Changed = true
		case errLoop:
			r.Repeated = true
		case errConflict:
			r.Conflict = true
		case errUnproven:
		case errHold, errPause:
			r.Stop = code
			code = temporary
		default:
			r.State = "failed"
			if err == errIdentity {
				r.Identity = "failed"
			}
			if err == errSchema {
				r.Malformed = true
			}
			if !contains(code, identityFailure, malformed, badRecords, temporary, "source_stale", "authentication_or_block", "source_migration_suspected", "source_unreachable") {
				code = "source_unreachable"
			}
		}
	}
	if r.Target.InventoryAuthority == "discovery_only" {
		if !r.validated() {
			code = identityFailure
		}
		if contains(code, identityFailure, malformed, badRecords, "unproven_empty") {
			r.State = "failed"
		}
		if r.State != "failed" && r.Target.SourceActivation == "active" && code != temporary && (len(r.Jobs) > 0 || code == healthy) {
			code = discovery
			r.Reason = "discovery_only_no_absence_authority"
		}
	}
	if r.State == "failed" {
		r.Jobs = nil
		r.Matches = nil
		r.Inventory = nil
		r.Status = "failed_technical"
		r.ErrorType = code
	} else if contains(code, healthy, degraded) {
		if r.Target.SourceActivation != "active" || r.Mode != "full_authoritative" || r.Target.InventoryAuthority != "authoritative" {
			code = unproven
		} else {
			r.Complete = true
			r.InventoryComplete = true
			r.State = "complete"
			r.Authority = "authoritative_inventory"
			if r.Declared {
				r.Terminal = "authoritative_total"
				r.Value = *r.Total
				r.More = ptr(false)
				r.TerminalPage = true
				r.Stop = "reported_total_reached"
			}
		}
	}
	r.Health = code
	r.Usable = len(r.Jobs) > 0 && !contains(code, identityFailure, malformed, badRecords, "pagination_loop")
	if r.Usable && code == discovery {
		r.Authority = "positive_only"
	}
	if err != nil && err != errHold && err != errPause {
		r.Stop = code
	}
	r.Stop = first(r.Stop, code)
	if r.Reason == "" {
		if r.Complete {
			r.Reason = r.Stop
		} else {
			r.Reason = code
		}
	}
}
