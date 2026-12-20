# Ping architecture

This document describes the current system structure. Normative source-safety
rules live in [Source Contracts](SOURCE_CONTRACTS.md); commands and deployment
procedures live in [Operations](OPERATIONS.md).

## System flow

```text
cmd/ping → registry + profile + freshness configuration
         → scanner → HTTP adapters or Playwright over JSONL
                   → normalized jobs, inventory, failures and evidence
         → finalizer → coverage and source health
         → eligibility, preference, lifecycle and ranking
         → review files and optional local SQLite
         → sealed dashboard input → staged Supabase sync → managed Sheets
```

## Primary components

The Go executable coordinates the pipeline in `internal/ping`. It owns
source authority, lifecycle and persistence to Supabase. Separate Node.js
processes handle browser navigation, role review, SQLite and Sheets.
See the [worker protocol](BROWSER_PROTOCOL.md) for framing and cancellation.

| Files | Responsibility |
|---|---|
| commands.go, pipeline.go, dashboard.go | Flags, scan orchestration, staging and publication order |
| target.go, registry.go, adapters.go | Reviewed fields, stable keys, overlays and provider dispatch |
| scanner.go, http.go, cooldown.go, schedule.go | Concurrent work, request budgets, holds, retries and admission |
| node.go, browser.go, linkedin.go, browser/*.mjs | Subprocess lifecycle, navigation, authentication and DOM extraction |
| job.go, finalize.go, report.go | Normalization, inventory, authority and coverage |
| review.go, student.go, education.go, profile.go, ranking.go | Batching, HTML and RE2 evidence, date and identity joins, validation of returned positions |
| review/{profile,eligibility,education,selection,preferences,ranking,rules}.mjs | Profile policy, student gates, detail priority, preference scoring and stable ordering |
| ownership.go, lifecycle.go, freshness.go, retention.go | Persisted identity, state transitions and time policy |
| artifacts.go, review/{brands,diagnostics,reports}.mjs | Atomic local files, parent coverage, student diagnostics, Markdown and CSV |
| local.go, review/local.mjs | Local search and student results in the existing SQLite schema |
| store*.go, payload.go, sync*.go, journal.go | PostgREST reads, chunking, per-scope commit and recovery |
| sheets*.go | OAuth, HTTP retries, approved Sheets operations, industry lookup and timestamps |
| review/{views,sheets}.mjs | Ten managed views, protection checks, writes, formatting and publication status |
| events.go, receipts.go, telemetry.go | Bounded public events and acquisition receipts |

## Review and publication

The review worker operates on ordered batches. Go decodes YAML and HTML
entities and evaluates user-supplied regular expressions with RE2. JavaScript
validates profile values and uses the matching evidence to decide eligibility,
score preferences and explain each score. Go checks returned indices, applies
exact deduplication and retention, and joins the original jobs to their
lifecycle annotations. Diagnostics describe matches before output limits.
Mapped brands appear in coverage and the dashboard roster only.

Go sends dashboard rows to a fresh worker after reading Supabase. JavaScript
projects the tabs and requests one Sheets operation at a time. Go owns the
credentials and binds worksheet IDs to exact managed names from the protection
read and confirmed additions. It checks every operation, range and field mask
before sending a batch. Only a successful HTTP response advances the worker.
The final status write follows formatting. A failed publication cannot mark a
run published.

## Adapter boundary

Each source owns a session and cookie jar. Six workers by default process
HTTP sources. One serial consumer handles the browser. Go commits results
in registry order and reports completions as they arrive. A provider failure
is contained to its source. Losing required review decisions stops the
pipeline before synchronization. Context cancellation interrupts pacing and
requests, and bounds subprocess shutdown.

Adapters add normalized jobs, inventory identities, item failures and
observations to a scan. The finalizer checks identity and accounting before
assigning state. `Result.Authoritative` rechecks the evidence when lifecycle
and persistence consume it. A mutation restart discards the first inventory
and retains consumed requests.

## Identity hierarchy

Ping deliberately separates four identities:

```text
canonical company
    -> logical source scope
       -> source/config fingerprint
          -> provider-owned job observation
             -> optional exact canonical job equivalence
```

- A logical scope is normalized `canonical company + source_scope`; omitted
  scopes become `default`.
- The source/config fingerprint binds stable provider settings such as tenant,
  board, endpoint, host, and reviewed identity evidence. Operational request
  budgets do not define source identity.
- Provider job identity prefers a namespaced stable source ID, then normalized
  canonical URL, then the established deterministic fallback.
- Cross-source equivalence is opt-in and exact. Shared requisition/global IDs,
  exact apply URLs, exact first-party job URLs, or reviewed mappings qualify;
  title/location similarity does not.

Multiple source scopes may represent one employer without allowing one scope
to close another scope's jobs. The production registry currently has one scope
per company, but the storage model supports independently authoritative sibling
scopes.

## Inventory and hydration

Inventory existence is distinct from successful detail hydration. Adapters may
return a complete stable-ID inventory while some details are unreadable. The
central finalizer compares authoritative totals and terminal evidence with
`inventory_items_collected`, while `jobs_collected` remains the usable
normalized output count.

For an authoritative inventory, unreadable stable identities protect matching
prior lifecycle rows from false absence. They do not create placeholder jobs.
Rejected deterministic records, unexplained accounting gaps, incomplete
inventory, or contradictory identity still fail closed. Valid earlier pages
may be retained as positive-only partial progress for explicitly reviewed
late-transient-failure paths.

Greenhouse, SmartRecruiters, Ashby, BambooHR, Deel, Paycor and PeopleSoft
separate inventory from detail hydration. Lever and Cornerstone can retain
partial progress after specific transient failures.

Provider-specific subpaths remain explicit: ADP Workforce Now and ADP MyJobs;
iCIMS Jibe, iCIMS Radancy, and the iCIMS legacy portal; plus the separately
reviewed browser-rendered HTML, public JSON variants, SAP SuccessFactors, and
Workday contracts. These labels describe architecture; each runtime result must
still pass central finalization.

## Lifecycle, freshness, and urgency

Production history lives in Supabase `tracked_jobs`; there is no second
lifecycle store. `tracked_job_source_scopes` records scope ownership.

- First observation creates `first_seen_at`; re-observation advances
  `last_seen_at`.
- A missing job becomes `possibly_missing` after one qualifying complete
  absence and `removed` after two by default.
- Failed, incomplete, capped, discovery-only, manual, unsupported, or
  cooldown-skipped runs do not increment missing evidence.
- Reappearance restores the observing scope to active, clears its missing
  count, and preserves first-seen/removal history.
- A reliable explicit closed/expired state or passed explicit deadline may
  close immediately.
- A canonical job remains active while any owning source scope remains active.
- Intentional source-scope retirement is a separate approved administrative
  RPC; registry removal is never inferred as retirement.

Employer posting evidence determines the freshness band. Missing, malformed,
naive and future posting dates publish as unknown. `first_seen_at` measures
discovery and can bound storage age when posting evidence is absent. Urgency
evaluates explicit closure and deadlines before age. Ranking can award recency
points for a verified posting date.

## Persistence boundary

Source synchronization is staged and scope-local:

1. Begin a session bound to exact source scope/config identity.
2. Stage normalized positive observations in bounded chunks.
3. Finalize the same scope transactionally.
4. Reconcile absence only when the final result is authoritative.
5. Derive canonical activity across all owners of affected jobs.
6. Commit the idempotency result and any accepted checkpoint atomically.

Current server-enforced staging ceilings are 200 rows and 524,288 serialized
bytes per chunk. Clients omit nullable and empty values that the staging RPC
restores and size chunks from each row's serialized bytes. The storage policy
prunes jobs older than 60 days and confirmed closures in separate bounded
batches. Staleness affects output eligibility. Maintenance keeps finalized sync
history for seven days and protects application-linked records.

Follow the bootstrap instructions in `sql/supabase_schema.sql` and the staged sync migrations for a clean database. The ordered
migration path is:

1. `20260924_staged_source_sync.sql`
2. `20260925_drop_legacy_source_sync.sql`
3. `20261009_phase3_source_reliability.sql`
4. `20261010_phase5_multi_scope_lifecycle.sql`
5. `20261010_phase5_bounded_retention.sql`
6. `20261010_phase5_pgcrypto_digest_resolution.sql`
7. `20261010_phase5_scope_local_finalizer.sql`
8. `20261010_phase6_incremental_checkpoints.sql`
9. `20261015_optimize_source_sync_finalizer.sql`
10. `20261202_retention_and_sync_accounting.sql`
11. `20261212_dashboard_sync_recovery.sql`

The latest finalizer serializes each logical source scope across scans and with
explicit source retirement, uses a scope/key index for ownership enumeration,
and writes canonical lifecycle only when the ownership-derived state differs.
It validates observed keys and reconciles missing-owner transitions without a
full-table canonical update. Materially stable jobs and owners update only
`last_seen_at`, avoiding assignment of unchanged wide/material values.
The finalizer reports material updates separately from unchanged observations.
An unchanged observation can still write a heartbeat. Aging and urgency are
computed at publication time.

That heartbeat update is **not generally HOT eligible** on `tracked_jobs`:
`tracked_jobs_retention_removed_idx` indexes
`coalesce(removed_at, last_seen_at, first_seen_at)`. The retained optimization
still removes speculative conflict work for ordinary existing rows, avoids
unnecessary wide-column assignments and no-op canonical writes, and bounds
ownership lookup to indexed affected keys. Those are verified structural work
reductions, not proof that the production timeout is resolved. Wide JSONB
comparison, the required `last_seen_at` write and its index maintenance, large
single-scope inventories, locking, and transaction duration remain rollout
measurements. Retention indexes and freshness semantics are unchanged.

Migrations are forward-only historical records. Do not edit an applied
migration to express a later change.

## Source health and cooldown

`job_source_health` stores a transient failure streak and cooldown per
source/config fingerprint. Comparable timeout, connection, HTTP 429, and
selected 5xx failures participate. Identity, schema, pagination, mutation,
configuration, and safety-limit failures do not.

Source cooldown begins at the third comparable failure. The third failure waits
6 hours, the fourth waits 12 hours, and later failures wait 24 hours. Workday
listing HTTP 429 responses can set a deadline from the first failure. A longer
provider deadline takes precedence. The same host is held until its deadline.

When any Workday cooldown has expired, a single worker scans Workday while
other workers process independent sources. It gives previously authoritative
boards outside the recovery queue first access, then admits at most 16 expired
cooldowns, then processes the other Workday boards. The recovery order is
oldest observation first, with prior authoritative inventory breaking ties.
Two physical Workday listing 429s on distinct hosts within 60 seconds pause
new Workday listing sends for 60 seconds, followed by a minute at three seconds
between sends. Deferred sources have no absence authority. Cross-host deferrals
leave source health untouched. A same-host deferral can carry the host deadline
forward without adding a failure to the source streak.

When adaptive scheduling is enabled, a reviewed telemetry profile sets the
lane budget. Admission prioritizes verified warm boards and reserves capacity
for one affordable recovery board after warm work. Explicit POST estimates
take priority. Unmeasured boards use the larger of the fallback and historical
floor. Partition planning uses the source budget. The lane charges each physical
POST at dispatch and checks remaining time again after pacing. This revision
approves no adaptive profile or post-pause trial. Unapproved profiles fail
before collection. All results still go through finalization.

SuccessFactors selects the sealed table profile first, then checks reviewed
recovery contracts. Other targets use baseline parsing. The three routes share
transport, request accounting and mutation handling. Profile mismatches fail
before dispatch.

## Incremental architecture

Production acquisition uses full crawls. No provider is enabled for
incremental selection. The Go store validates bounded checkpoint data and
passes a candidate to the unchanged SQL transaction only for a qualifying
scope.

If future evidence supports an incremental path, it must bind checkpoint state
to source scope, provider identity, config fingerprint, and strategy version;
fall back to full crawl on ambiguity; schedule full reconciliation; and never
infer absence from an incremental slice. A 304 is not an empty inventory, and
a previously seen ID alone cannot justify skipping hydration.

## Outputs and views

Runtime outputs preserve normalized jobs and rich diagnostics. Coverage states
include fetched, fetched with no matching roles, manual review required, not
implemented, failed technical, cooldown skipped, and parent-source variants.

The Sheets dashboard is a projection, not a second ranking or lifecycle store.
`New Jobs`, `Active Jobs`, and six industry tabs use the canonical active ranked
dataset. Industry comes from `config/company_industries.yaml`, not title
keywords. Publication fails before modifying Sheets when company-to-industry
mapping is incomplete or ambiguous. `Applications` remains user-controlled.

## Extension points

Adding a company on an existing reviewed platform is a registry/onboarding
change. Adding a source type requires an adapter, a `contracts`
entry, deterministic fixtures, scanner registration, and an isolated candidate
before any production proposal. In either case, follow the complete onboarding,
activation, and rollback gates in [Source Contracts](SOURCE_CONTRACTS.md).
