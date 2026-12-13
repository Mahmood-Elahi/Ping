# Operations

This guide covers local setup, configuration, safe execution, outputs,
persistence, and deterministic verification. Read
[Source Contracts](SOURCE_CONTRACTS.md) before changing a source or running a
canary.

## Setup

Use Python 3.11 and install from the repository root:

```powershell
python -m venv .venv
.\.venv\Scripts\Activate.ps1
python -m pip install uv
uv sync --locked --dev
python -m playwright install chromium
Copy-Item .env.example .env
```

`pyproject.toml` declares runtime and development dependencies, `uv.lock`
pins the complete cross-platform resolution, and `requirements.txt` is a
generated runtime-only compatibility export used by Docker and the existing
workflow. Regenerate it with
`uv export --locked --no-dev --no-hashes --no-emit-project -o requirements.txt`
after any dependency change.

Docker is optional infrastructure. Production runs Python directly in GitHub
Actions; no active workflow or production integration depends on a container
image. The checked-in `Dockerfile` and `.dockerignore` retain their existing
security protections, but an actual image build has not been verified for this
release and container deployment must not be advertised as verified.

The base `.env.example` documents supported names. Do not rename environment
variables for branding and never commit real values.

| Integration | Variables |
|---|---|
| LinkedIn | `LINKEDIN_USERNAME`, `LINKEDIN_PASSWORD`; optional `LINKEDIN_LI_AT`, `LINKEDIN_COOKIES_FILE`, `LINKEDIN_CHROME_PROFILE_DIR` |
| Document generation | `GOOGLE_API_KEY`, `GPT_4O_API`, `GPT_4_1_API` |
| Optional enrichment | `TAVILY_API_KEY` |
| API | `API_KEY`, `ADMIN_API_KEY`, `ENABLE_API_MIGRATIONS`, `ALLOWED_ORIGINS`, `LOG_LEVEL` |
| Supabase | `SUPABASE_URL`, `SUPABASE_SERVICE_ROLE_KEY` |
| Lifecycle/sync | `CLOSE_AFTER_MISSING_RUNS`, `SUPABASE_REQUEST_TIMEOUT_SECONDS`, `SUPABASE_SYNC_MAX_ATTEMPTS`, `SUPABASE_SYNC_RETRY_DELAY_SECONDS`, `SUPABASE_SYNC_CHUNK_ROWS`, `SUPABASE_SYNC_CHUNK_BYTES` |
| Google Sheets | `GOOGLE_SHEET_ID`, `GOOGLE_CREDENTIALS_PATH`, `NEW_JOB_WINDOW_DAYS` |

The service-role key and Google service-account file are backend secrets. Do
not expose them to client code, logs, fixtures, or committed artifacts.

## Command safety

| Command class | Network | External mutation | Notes |
|---|---:|---:|---|
| `pytest`, registry/source-integrity validation, report scripts | No | No | Preferred verification path |
| Dashboard `--dry-run` | No scan | No | Prints the plan only |
| Dashboard `--audit` | Yes | No | Live scan and diagnostics; Supabase, Sheets, SQLite disabled |
| `main.py search` | Yes | May write local artifacts/SQLite | Contacts selected providers |
| Student scan | Yes | May update local/Supabase lifecycle | Review flags and credentials first |
| Dashboard normal run | Yes | Yes: Supabase and Sheets | Production-capable operation |
| Canary validator without `--run` | No | No | Lists/reviews plan |
| Canary validator with `--run` | Yes | No persistence by design | Requires explicit authorization and bounded target |
| Retention execution or scope-retirement RPC | Yes | Yes | Administrative; require exact reviewed target |

Never treat a dry deterministic validation as live source health. Never run a
full-company scan merely to validate documentation.

## Search CLI

Direct company sources:

```powershell
.\.venv\Scripts\python.exe main.py search "Software Engineer" `
  --locations "Canada" "Remote" `
  --scrapers company_careers `
  --max-jobs 5
```

LinkedIn only:

```powershell
.\.venv\Scripts\python.exe main.py search "Data Scientist" `
  --locations "Remote" `
  --scrapers linkedin `
  --max-jobs 5
```

Combined:

```powershell
.\.venv\Scripts\python.exe main.py search "Software Engineer" `
  --locations "Canada" "Remote" `
  --scrapers linkedin company_careers `
  --max-jobs 5
```

`--max-jobs` controls retained results per site/location in the general CLI;
provider adapters may need to enumerate more raw rows to establish their own
completion contract. Use `main.py search --help` for the current parser.

LinkedIn can also run through
`python -m src.scraper.search.linkedin_scraper`. It is browser automation and
may encounter authentication, rate limits, or challenges. Use small bounded
runs, comply with applicable terms and law, and never interpret a challenge or
empty page as authoritative coverage.

## Student workflow

Plan without scanning:

```powershell
.\.venv\Scripts\python.exe scripts\update_student_dashboard.py --dry-run
```

Live audit without Supabase, Sheets, or SQLite mutation:

```powershell
.\.venv\Scripts\python.exe scripts\update_student_dashboard.py --audit
```

Normal update:

```powershell
.\.venv\Scripts\python.exe scripts\update_student_dashboard.py
```

`--skip-sheets` still updates Supabase. `--max-jobs` limits retained eligible
jobs per company, not necessarily raw provider requests. `--as-of` supplies an
explicit UTC-aware reference time for deterministic replay/testing.

The managed Sheets tabs are `New Jobs`, `Active Jobs`, `Companies`, `System
Status`, `Tech & AI`, `Chips & Hardware`, `Mobility & Robotics`, `Energy &
Industrial`, `Finance & Fintech`, and `Consumer & Health`. `Applications` is
never modified.

Posting Age in the managed job tabs comes from the employer's posting evidence,
evaluated as of the dashboard run. A missing or unusable date displays
`Posting Date Unknown`. New Jobs shows `Newly Posted` for the configured
New band, and `Recently Discovered` for a Ping observation inside the
`NEW_JOB_WINDOW_DAYS` window. A row can show both, or it can show only
discovery alongside an older or unknown posting age. A stale job within the
configured storage age limit can appear in New Jobs during that discovery
window when the stale-output filter is enabled. It stays out of Active Jobs
and industry tabs.
Ping checks worksheet protections before writing. Protection on a managed tab
blocks publication before any resize, clear, write, or formatting. Other
worksheets are outside the managed set.



The checked-in workflow `.github/workflows/hourly-job-radar.yml` retains its
legacy identifier intentionally. Despite the historical “hourly” name, its
cron is exactly `17 */6 * * *`, every six hours at minute 17 UTC. It expects
`SUPABASE_URL`, `SUPABASE_SERVICE_ROLE_KEY`,
`GOOGLE_SERVICE_ACCOUNT_JSON`, and `GOOGLE_SHEET_ID` to be supplied through
GitHub Secrets. The service-account JSON is materialized as a mode-restricted
temporary file; it is never checked in.

Production preflight and the dashboard update run behind a public-CI logging
boundary. Ordinary stdout, stderr, descendant-process output, traceback text,
raw job records, integration responses, and local paths remain in
runner-temporary private logs. The dashboard has a separate versioned JSON-lines
channel containing only validated company names, bounded counts, canonical scan
states, allowlisted reason categories, stage states, durations and sanitized
source failure receipts. The wrapper
validates every event again before writing readable Actions output or the job
summary; malformed, multiline, oversized, unknown, or control-character-bearing
events are rejected without echoing their content. The operational child cannot
write GitHub command files directly.

Search the ordinary Actions log for `Ping report: Source failure`. The
Workday, SuccessFactors, Phenom, ADP, PeopleSoft, static HTML and browser
collectors can emit one receipt per failed or incomplete company. The receipt
contains the adapter, stage, exception class, fixed message, last observed HTTP
status and numeric position when available, inventory counts, rejection
categories, and mutation counters for the original and replacement traversal
when available. A missing HTTP status means the observer had no status for
that request. Browser outcomes are available where the collector supplies a
known HTTP failure message. Response structure evidence comes from a media
type, size header, body shape and allowlisted schema keys when Requests has
already read the body. No additional provider request or body read is needed.
URLs, identifiers, arbitrary field names and values, and exception text stay
outside the receipt.

Company events are flushed as each contained source result finishes. A later
ranking, Supabase, source-health, dashboard-read, or Sheets failure therefore
does not erase completed source results. When scanning stops early, the wrapper
reports only observed companies and explicitly leaves unattempted companies
unclassified. The channel never carries exception text, request or response
content, credentials, endpoints, job descriptions, or candidate data. The
workflow uploads no diagnostic artifacts and deletes its temporary credentials,
private logs, and reporting sidecars in an always-run cleanup step.

### Acquisition-stage summary

The scheduled dashboard's public CI report emits an additive
`acquisition_summary` event with `acquisition_version: 1`. The existing
`scan_summary.attempted_companies` field, its rendered `attempted` label, and
the dashboard console's `Sources attempted:` line count represented terminal
results, including synthetic skips. The legacy
Workday `adapter_attempted` label counts non-skipped outcome rows. Legacy
report fields, receipt formats, and terminal coverage classifications are
retained for existing consumers. The new summary reads as follows.

| Field | Counting rule |
|---|---|
| `all_sources`, `workday` | The effective dashboard roster and its Workday subset. A source is one configured binding slot. |
| `configured`, `represented` | Input roster slots and slots with a terminal scanner result, respectively. A finished scan has one terminal result per slot, including synthetic outcomes. |
| `selected` | Slots assigned to a scan queue after legacy recovery overflow. Active stored cooldown, manual review, and unsupported routes can still prevent invocation. |
| `adapter_invoked` | Distinct slots whose adapter call was entered, after cooldown and adapter/session setup. |
| `enumeration_confirmed` | Distinct slots that returned metadata with independent terminal and accounting evidence before the central authority gate. The observation uses a copy and the existing terminal-evidence rules. A traversal can meet this criterion and fail source identity or authority review. |
| `enumeration_unavailable` | Invoked slots whose traversal boundary could not be established, including adapters with no adequate terminal or explicit partial evidence and calls interrupted before returning that evidence. |
| `enumeration_completed` | Exact completion count when all invoked slots have an observed traversal outcome. A positive `enumeration_unavailable` makes the exact count `null`; `enumeration_confirmed` supplies the observed lower bound. |
| `authoritative_complete` | Terminal results accepted by the existing `authoritative_for_absence` predicate. |
| `internally_deferred` | Distinct slots with any observed internal deferral. These include overflow, stored cooldown, admission backpressure, provider hold, and other existing internal deferrals. |
| `recovery_overflow`, `stored_cooldown` | Synthetic pre-adapter overflow results and terminal skips due to persisted active cooldown, respectively. |
| `request_admission_backpressure`, `provider_hold`, `other_internal_deferral` | Cross-host admission pause, request held by an existing host/source provider deadline, and other contained internal skips, respectively. A hold differs from receiving a new physical 429. |
| `http_response`, `provider_failure`, `transport_failure` | Distinct slots with a witnessed managed Workday HTTP response or a scanner-caught HTTP exception carrying a response, an observed HTTP 4xx/5xx response, or typed transport evidence (connection, timeout, body-stream or decode failure). These fields summarize observed evidence and can overlap. |
| `unknown_failure_stage` | Distinct slots with a technical failure lacking typed stage evidence, or a managed dispatch that ended without a status or typed transport failure. Diagnostic text alone supplies no physical-response evidence. |
| `workday_listing_posts.sources`, `.requests` | Distinct slots with at least one admitted dispatch and the total number of admitted dispatches across their managed Workday CXS listing POSTs. Dispatch is observed at the Requests call boundary. Provider receipt is independently evidenced only by a response. |
| `workday_listing_posts.http_responses`, `.http_429`, `.provider_failures`, `.transport_failures`, `.unresolved` | Counts of managed dispatches with a status, status 429, status 400–599, typed transport failure, or neither a status nor typed failure, respectively. A body-read failure can follow observed headers and count in both response and transport totals. |
| `scan_finished` | The scan returned its terminal coverage report. If false, the record is an observed prefix and preserves the planned selection count. A hard stop can prevent emission of the acquisition summary altogether. |

The managed POST channel excludes Workday detail/identity GETs, non-CXS
traffic, other adapters, browser traffic, and lower-level connection attempts.
It reuses existing listing receipts for sequence, timing, and per-source
correlation without publishing URLs, request bodies, header values, or
exception text. A report with adequate channel observation and no dispatch
shows zero. The channel is `null` when unavailable, including an absent
Workday roster, an uninstrumented Workday session, or lost request evidence.
The optional process-isolated Workday lane retains its existing receipts and
terminal accounting. The new summary reports Workday selection, invocation,
enumeration, and transport totals as unavailable for that lane. When reporting
collection or rendering fails, the legacy coverage event remains independently
readable.

Review two ordinarily scheduled, reconciled scans after any separately
authorized rollout. Reconcile configured and represented slots, queue and
deferral assignments, request sequence and HTTP status totals, and enumeration
versus authority, accounting for explicit missingness. Check zero additional
provider dispatches and no measurable acquisition slowdown outside baseline
variation. Revert the reporting change for unsafe disclosure, broken rendering,
ambiguous zeros, or measurable slowdown beyond baseline variation.

### Workday recovery identity gate

`PING_WORKDAY_RECOVERY_IDENTITY_GATE=true` enables B1a for the legacy scheduled
dashboard. An unset or false value leaves it off. The gate screens
expired-cooldown recovery candidates for an active, authoritative Workday
route and the adapter's exact configured employer, scope, site, tenant,
HTTPS first-party evidence and approved apply-host binding. Eligible sources
keep their existing order and the 16-slot cap. An exclusion receives a
terminal skip with reason `workday_recovery_identity_unavailable`, zero
requests, zero source-health writes and zero absence authority.

An evaluated gate emits `acquisition_summary` v2 with `workday_recovery`
counts for `identity_unavailable`, `identity_eligible`, `admitted`, `overflow`,
and `admitted_contacted`. The first four describe the queue decision.
`admitted_contacted` counts admitted sources with an observed managed listing
POST and is `null` when the transport observation is unavailable. Existing
fields retain their shape. `selected` accounts for exclusions and
`internally_deferred` includes their terminal skips. The report reader
accepts both versions. An unevaluated gate emits the original v1 event without
the recovery group.

Each excluded source emits `workday_identity_exclusion` and a skipped
`workday_result` with the same run-local `source` number used by
`workday_post`. Reconcile one queue or exclusion receipt and one terminal
receipt per configured Workday source. Check exclusion IDs against listing
dispatch IDs and reconcile the POST receipt counts and sequences with the
acquisition summary. Missing or unreconciled dispatch observations display as
unavailable, while a reconciled source with no dispatches shows zero. With
the gate on, recovery overflow counts the eligible queue after identity
exclusions. Reconcile the excluded sources and admission cutoff before
comparing overflow with the legacy queue.

With the gate off, a source missing identity can retrieve jobs and supply
non-authoritative persistence input. It can also try bounded site discovery
after a configured route returns 404 or 422. A mismatched binding detected
in adapter preflight stops before requests. The C2 historical sample
(#436–#441) observed zero managed listing contacts for missing-identity
sources. Unmetered traffic and production jobs persisted from their scans
were unmeasured. A configured discovery-only source with valid identity can
also supply positive jobs if it acquires inventory. Review the possible loss
of positive intake from excluded recovery candidates before separately
authorizing activation.

After merge, leave the flag off for a production smoke check on the next
ordinary scheduled run. Verify the dashboard reaches its usual publication
stages, reports acquisition v1, and reconciles the existing Workday queue,
terminal and POST receipts. Record Workday and non-Workday COMPLETE, provider
responses, and discovery-only intake as a disabled-path reference. Use #443
as a historical reference with 370 authoritative COMPLETE (11 Workday and
359 non-Workday), 13 Workday sources issuing 52 managed listing POSTs, and
two HTTP 429 responses.

After separately authorized activation, measure six normal scheduled runs.
Keep identity repairs and non-Workday production changes outside that window
unless explicitly authorized. Record each run's eligible admissions, admitted
sources with an observed listing dispatch, identity exclusions, authoritative
Workday COMPLETE and non-Workday COMPLETE, provider responses (including 429s),
request pacing, and discovery-only and other non-authoritative positive
intake. Review positive intake from the authorized persistence evidence and
record unavailable observations as such. Reconcile every configured source to
one terminal outcome and require zero recovery slots, provider requests,
source-health writes and absence authority for excluded sources. Check the
existing request limits, cooldowns, provider holds and throttle behavior in
each run. Compare the six results with the disabled-path references under
comparable eligibility and provider conditions.

More than 11 Workday COMPLETE is a desired outcome. C2's six-to-16 admission
change describes its snapshot. If eligible admissions rise without more
contacts, examine request admission and provider capacity in D1. If
contacts rise without more COMPLETE, classify provider failures, identity
failures, incomplete enumeration and other authority blockers.

Clear the flag or set it to false to roll back. Roll back for any excluded
dispatch or health write, consumed slot, terminal-accounting gap, or authority
or request-protection violation. Use the multi-run comparison to assess
material intake loss, degraded provider behavior or reduced non-Workday
coverage before continuing. Confirm restoration in the next normal run.

### Workday transport baseline

The normal scheduled dashboard reports one `workday_post` receipt per admitted
CXS listing POST, including POSTs used for pagination, partitioning, and
collection restarts. Receipts include HTTP status when available, parsed
`Retry-After` or its disposition, any deadline set by the existing host cooldown
policy, and elapsed time through response or transport failure. Sequence,
elapsed start time, and start-to-start gaps across the scan and on the same host
use the monotonic clock. Requests can finish out of order. The host ID is the
first 16 hex characters of SHA-256 of the lowercase hostname. The public log
contains no raw hostnames, URLs, headers, request bodies, or response contents.

Join receipts and deferrals to `workday_queue` or `workday_identity_exclusion`
by the run-local `source` number.
Positions start at one in the existing serial Workday queue or among Workday
submissions to the shared workers. `recovery_overflow` positions are ranks in
the eligible recovery queue beyond the existing admission limit. Source-level
cooldown and overflow skips appear in `workday_result`. A host cooldown,
cross-host pause, or same-source 429 that prevents dispatch appears in
`workday_deferral`. Adapter attempts include sources held at transport
admission. The total for sources with a physical POST is reported separately.
A transport rejection contributes zero physical POSTs. The run log includes
POST counts by source and host and HTTP status counts by host. The summary
reports the existing per-run COMPLETE count separately from absence-authorized
source counts.

Rolling 24-hour coverage counts each current source configuration once if it
has a recorded authoritative inventory strictly within the 24 hours ending at
the scan's UTC reference time, or gains one in the current scan. It uses the
existing source-health snapshot and the current central finalizer results.
This coverage measure does not grant current-run absence authority.

Review telemetry from two normal scheduled runs before enabling any new
Workday scheduler. Record physical POST and 429 totals, affected host IDs,
request latency and spacing, retry deadlines, queue deferrals, per-run COMPLETE,
rolling coverage, and workflow duration. Confirm the reports contain no
rejected events or unexplained gaps in request sequences or source outcomes.
Use the observed range to establish the rollout baseline and evaluate any
short-lived coverage, runtime, or 429 threshold breaches.

The separate scheduler change must warn when physical Workday 429s exceed
twice the reviewed baseline, workflow runtime exceeds 45 minutes, or per-run
COMPLETE falls by more than 10 from the reviewed baseline. It must also warn
on any unauthorized absence or closure, shortened cooldown, or breached
request limit. Use the operator-controlled scheduler flag to restore the
current scheduling path. Roll back immediately for an authority, cooldown, or
request-limit violation. Compare an isolated 429, runtime, or coverage breach
with the baseline range before deciding whether to roll back.

### Adaptive Workday scheduler review

The default dashboard path uses the existing scheduler. The adaptive path
requires `PING_WORKDAY_ADAPTIVE_SCHEDULER=true` and a local JSON file named by
`PING_WORKDAY_REVIEWED_PROFILE`. In GitHub Actions, set these as repository
variables after approving the profile and placing it at a checkout-relative
path. Empty or unset variables leave the default scheduler in use. Operators
must review physical transport receipts from two normal scheduled production
runs before preparing the file.
The profile records two distinct `reviewed_scheduled_run_ids`, a measured
`p90_post_seconds`, and `expected_posts` by exact source-health key. Estimate
board costs from complete physical-request receipts, with conservative headroom
for partitioning and mutation checks. An explicit `unknown_board_posts` applies
to sources with insufficient measurements. Set reviewed `lane_posts` and
`probe_posts` ceilings at or below 1,000 and 200. The largest permitted values
are engineering bounds and require a separate assessment against the observed
provider traffic envelope. The scheduler requires an exact profile SHA-256 approved in the repository
after reviewers verify the run trigger and traffic caps. The allowlist is
empty until that review. A file and an enabled environment flag alone cannot
authorize the lane.

The adaptive scheduler gives recently authoritative Workday sources priority
and reserves room for the first affordable and eligible recovery board in the
rotating roster. After that board's turn, any warm board held before its first
POST by the reservation is reconsidered before additional recovery boards.
Additional boards with measured costs run in increasing estimated size, with
rotation breaking cost ties. Boards without an authoritative identity contract
are deferred. A physical 429 invalidates the current traversal. The next
permitted inventory starts from offset zero. Four physical 429s across the
lane stop further recovery admissions in that scan.

The isolated Workday process has a 1,200-second deadline and cannot run past
40 minutes of dashboard elapsed time. It can spend at most 120 seconds waiting
through the existing shared provider pauses. The isolated process limits
in-flight requests even if transport stalls. A source that stops on a budget
grants no absence authority. Runs #436 and #437 were manually dispatched.
They describe traffic up to 33 POSTs and cannot supply the required scheduled
receipts. Higher reviewed caps require evidence that the provider can sustain
them.

Clear or set `PING_WORKDAY_ADAPTIVE_SCHEDULER=false` to restore the default
path. Review the exact scope gains and losses in each run and compare physical
POSTs, 429s, provider deadlines, and workflow duration against the reviewed
baseline. [Offline admission analysis](../reports/workday-adaptive-admission/REPORT.md)

## Resume dashboard synchronization

The hourly workflow seals a versioned journal in Supabase before staging any
scope. The service role can read the journal and insert immutable input chunks.
Anonymous and authenticated roles have no table access. The journal holds the
normalized staged job rows, authority decisions, protected provider keys,
original observation time and scan ID, settings hashes, source-health rows, and
the fields used for Sheets publication. GitHub retains the existing public
reporting boundary. Journal data stays out of Actions artifacts.

Use the approved database connection to query the journal metadata:

```sql
begin read only;
select scan_id, status, original_workflow_run, created_at, lease_until,
       completed_at, format_version, chunk_count
from public.dashboard_sync_recovery
order by created_at desc limit 10;
rollback;
```

An `uploading` journal stopped before the first staged scope. Confirm that the
original workflow has ended and that there are zero staging sessions and
receipts for its scan ID before an operator removes that upload. A `pending`
journal has sealed inputs. Stop all other dashboard and direct database
synchronization writers, verify the original GitHub revision, and dispatch
the same workflow on that revision with `resume_scan_id`:

```bash
gh workflow run hourly-job-radar.yml --repo Mahmood-Elahi/Ping \
  --ref "$ORIGINAL_RELEASE_REF" -f resume_scan_id="$SCAN_ID"
```

Resume requires separate production write and workflow authorization. It
checks the input and schema versions, original configuration and revision,
checksums, and scan identity before reading committed scope receipts. It stages
only scopes without a receipt, using the original authority, observation time,
chunk settings and deterministic scope session ID. A terminated process can
leave a staged session. Reusing its ID allows already written chunks to be
validated and reused. It then persists the frozen source-health rows and retries
dashboard publication using the current persisted jobs. GitHub serializes
hourly and recovery jobs in one group. A 75-minute journal lease also excludes
concurrent recovery writers after an interrupted process. An operator can
release the matching lease early when every writer has been drained. An upload
or pending journal stops fresh acquisition at the dashboard entry point.

Resume within four days of the journal's creation. Keep the seven-day
synchronization receipt retention in force and defer manual receipt retention
or writer operations while a journal is pending. A missing chunk, checksum
mismatch, expired journal, incompatible release, or unexpectedly newer
observation requires operator review. Keep an expired pending journal private
and preserve its exact input and receipts before any approved discard. A
successful publication or approved `--skip-sheets` run marks the journal
complete and deletes the input chunks in the same transaction. Operator
maintenance can delete completed metadata older than seven days. A database
backup follows the project's existing backup retention and access controls.

## Production registry and related configuration

`config/target_companies.yaml` is the normal production registry. Each row has
a canonical `name`, reviewed `platform`, optional `source_scope`, exact
provider identity fields, source URLs/hosts, and safety bounds.

Important companion files include:

- `config/company_industries.yaml` — exactly one industry group per production
  company;
- `config/candidate_profile.yaml` — deterministic student preferences;
- `config/freshness.yaml` — freshness, urgency, absence, and retention policy;
- `config/company_parent_source_mappings.yaml` — reviewed parent-source
  mappings;
- `config/phase7_infrastructure_audit.yaml` — reproducible architecture audit;
- `config/remaining_source_recovery_pass.yaml` — latest 37-source closeout and
  36-source parked queue; and
- `config/pagination_completeness_recovery_batch*.yaml` — preserved recovery
  evidence and rollback/accounting decisions.

Files named `*_candidates.yaml`, `*_canaries.yaml`, `*_proposed.yaml`, or
`*_rollback.yaml` are isolated review/evidence inputs. Do not make the normal
loader read them. A candidate entry is not active production configuration.

Add a company only through the onboarding sequence in
[Source Contracts](SOURCE_CONTRACTS.md). Also assign its exact canonical name to
one industry group; validation and publication fail closed on missing,
additional, or duplicate assignments.

## Offline validation

Audit the production registry and retained artifacts without network access:

```powershell
.\.venv\Scripts\python.exe scripts\validate_source_integrity.py
```

Strict onboarding:

```powershell
.\.venv\Scripts\python.exe scripts\validate_source_integrity.py `
  --strict-onboarding `
  --retained-pattern "__no_retained_coverage__"
```

The concise classifications are `OK`, `REVIEW_CONFIG`, `TERMINAL_UNPROVEN`,
`SOURCE_STALE`, `MIGRATION_REQUIRED`, and `ARCHITECTURAL`. Use `--json` or
`--output` for machine-readable results.

The live-canary utility is safe to inspect without `--run`:

```powershell
.\.venv\Scripts\python.exe scripts\validate_source_integrity_canaries.py
```

Do not add `--run` unless the exact isolated registry, company, request budget,
and authority to contact that provider have been reviewed.

Other report/validation scripts under `scripts/` are deliberately narrow.
Read their parser and matching config/test before running them; names beginning
with `probe`, research/fingerprint scripts, and flags such as `--audit` or
`--run` may contact external sites.

## Outputs and interpretation

Generated artifacts normally live under ignored `jobs/` or `output/` paths.

| Pattern | Meaning |
|---|---|
| `job_postings_*.json` | Normalized jobs from the selected pipeline |
| `company_careers_ranked_*.json/.csv` | Ranked review data |
| `company_careers_coverage_*.md/.csv/.json` | Per-source coverage, authority, and diagnostics |
| `company_careers_failures_*.json` | Technical/manual follow-up records |
| `student_search_diagnostics_*.json` | Student filter/ranking diagnostics |

`fetched_no_matching_roles` means the source ran but no role matched the
current query. It is not equivalent to failure. Conversely, a source may
produce useful jobs while remaining incomplete and non-authoritative for
absence. Review `scan_state`, `source_health_code`, `scan_complete`,
`authoritative_for_absence`, terminal evidence, stop reason, and accounting
together.

## Supabase and retention

For a clean project, apply `sql/supabase_schema.sql`. For an existing project,
apply every migration in filename order and run `sql/phase5_multi_scope_verify.sql`
after the Phase 5 chain. Migrations and the clean schema must converge on the
same RLS/service-role-only model.

### Source-sync optimization deployment and rollback

`20261015_optimize_source_sync_finalizer.sql` contains `CREATE INDEX
CONCURRENTLY`; run the file with autocommit enabled. A migration runner that
wraps the whole file in a transaction is not compatible. Do not raise
`statement_timeout` as the rollout and do not remove or weaken retention
indexes to manufacture HOT-update eligibility.

The exact production sequence is:

1. **Approval required:** confirm the production GitHub Actions workflow is
   disabled. Keep its `17 */6 * * *` schedule unchanged.
2. **Approval required:** confirm every external writer is idle, including
   dashboard updates, finalizers, retention execution, scope retirement, and
   operator SQL sessions that can mutate the synchronization tables.
3. **Approval required:** confirm the approved Supabase backup/recovery
   capability, and record the recovery-point identifier, restore owner, and
   tested restore procedure.
4. **Read-only after database-access approval:** run
   `sql/20261015_source_sync_optimization_verify.sql` and save every result set.
   Preserve the complete `function_definition`, not only its hashes. The
   verifier reports exact stale-active-`removed_at` drift separately from every
   other lifecycle inconsistency.
5. Resolve any function-body mismatch before data remediation or migration.
   Save the deployed `pg_get_functiondef` result as plain SQL and run:

   ```powershell
   .\.venv\Scripts\python.exe scripts\compare_source_sync_finalizer.py `
     --deployed <captured-function.sql>
   ```

   `TOKEN_EQUIVALENT` proves only that the difference is whitespace, comments,
   or unquoted identifier casing. `TOKEN_DIFFERENCE_STOP`, a parse failure, or
   a missing deployed definition is a substantive/unresolved blocker. The tool
   never updates an accepted hash. Even for token equivalence, record the
   deployed definition and both fingerprints and make a separately reviewed
   repository change before accepting its exact normalized-body hash.
6. **Separate data-remediation approval required:** while the same writer
   freeze and recovery point remain valid, run
   `sql/20261015_canonical_removed_at_remediation.sql` as `postgres`. It must
   report exactly 81 eligible rows, zero other lifecycle inconsistencies, 81
   snapshotted rows, 81 updates, and zero postflight drift. The transaction
   creates
   `public.canonical_removed_at_remediation_20261015_snapshot`, revokes API and
   service-role access to it, and changes only canonical
   `tracked_jobs.removed_at`. Keep the snapshot through the observation window.
   Any count or guard mismatch rolls back the whole transaction and requires
   new diagnosis; never edit `81` merely to make it run.
7. **Read-only after database-access approval:** rerun the verifier and save all
   results. Require `canonical_lifecycle_inconsistency_count=0`,
   `canonical_stale_active_removed_at_count=0`, and
   `canonical_other_lifecycle_inconsistency_count=0`.
8. Require `PASS_BASELINE_READY` and `safe_to_apply_migration=true`. The
   verifier requires the sole overload to be exactly
   `public.finalize_student_job_source_sync(uuid) -> jsonb`; hashes the actual
   deployed PL/pgSQL body; checks owner `postgres`, `SECURITY DEFINER`, search
   path `public, extensions, pg_temp`, exact materialized execute ACL
   `postgres:EXECUTE:false` plus `service_role:EXECUTE:false`, effective
   execution for those two roles, and no `PUBLIC`, `anon`, or `authenticated`
   access. The owner's materialized grant-option flag is not ownership
   authority. The verifier also checks the exact checkpoint trigger, retention
   index, candidate scope index, and canonical/ownership lifecycle parity.
9. Preserve the deployed function definition, normalized body hash, owner,
   function configuration, execute ACL, overload inventory, trigger definitions,
   and index definitions with the recovery record. A signature alone is not a
   rollback record.
10. **Migration approval required:** recheck writer idleness, then apply
   `sql/migrations/20261015_optimize_source_sync_finalizer.sql` with autocommit
   enabled. The preflight compatibility block runs before `CREATE INDEX
   CONCURRENTLY`; the index statement runs outside an explicit transaction, and
   the function replacement runs in its own later transaction.
11. **Read-only after database-access approval:** rerun
   `sql/20261015_source_sync_optimization_verify.sql` and save every result set.
12. Require `PASS_OPTIMIZED` and `post_deployment_verified=true`. Confirm the
   exact two-column B-tree scope index is valid, ready, and live with no
   predicate, expression, included column, or reordered key; reconfirm the
   function body/security contract, sole overload, exact checkpoint trigger,
   exact retention index, and lifecycle parity.
13. **Separate approval required:** perform one controlled, bounded production
    synchronization for a reviewed source scope. Confirm lifecycle and
    source-ownership counts, replay idempotency, and the absence of unrelated
    scope changes.
14. Monitor PostgreSQL `57014`/statement-timeout events, finalizer duration,
    locks and lock waits, failed staging sessions, row/index write volume, and
    lifecycle integrity through the approved observation window. Offline tests
    do not prove production performance or that the timeout is resolved.
15. **Approval required:** re-enable the unchanged six-hour GitHub Actions
    schedule only after the controlled synchronization and monitoring checks
    succeed.

Stop immediately and keep all writers disabled for any verifier `STOP_*`
result, either required boolean being false, a backup/recovery gap, writer
activity, a baseline-preflight diagnostic, a concurrent-index failure, an
invalid/not-ready/not-live index, a definition/owner/configuration/ACL/overload
mismatch, trigger drift or duplication, lifecycle drift, a timeout, or
unexpected lifecycle/ownership changes. `IF NOT EXISTS` is not proof that a
same-named index has the required definition. If concurrent creation leaves the
exact named scope index invalid or unfinished, inspect its catalog identity;
drop only that index with `DROP INDEX CONCURRENTLY` and retry only under a new
approval. Never weaken a contract to continue the rollout.

Rollback the two changes independently:

- To reverse only the lifecycle remediation, keep writers disabled and run
  `sql/20261015_canonical_removed_at_remediation_rollback.sql`. It aborts unless
  all 81 canonical rows and their ownership aggregates still exactly match the
  snapshot, and it restores only the captured `removed_at` timestamps. This
  deliberately restores the known 81-row drift, so the verifier must return
  `STOP_CANONICAL_LIFECYCLE_DRIFT`; do not proceed to migration. Do not use this
  rollback after legitimate lifecycle changes.
- To reverse the optimization, disable writers again, restore the captured
  pre-deploy function definition and its owner/configuration/ACL, verify it,
  and then decide whether to retain the additive index. If and only if the saved
  baseline verifier output exactly matched the repository baseline, reapplying
  `sql/migrations/20261010_phase5_scope_local_finalizer.sql` is the verified
  function rollback. Dropping the additive index is optional; if required, use
  `DROP INDEX CONCURRENTLY IF EXISTS
  public.tracked_job_source_scopes_scope_source_idx;` in autocommit mode after
  checking its exact identity.

After either rollback, rerun the read-only verifier and save the result before
re-enabling writers. Keep the remediation snapshot as audit evidence. The prior
function also restores the prior timeout risk, so rollback is not evidence of
recovery.

Normal source sync uses bounded retry and staged chunks. The default absence
threshold is two qualifying runs. The storage policy keeps a 60-day maximum job
age, zero-day removed-row retention, and seven-day sync-history retention.
Staleness is an output filter evaluated at publication time. Retention uses a
trusted employer posting timestamp or, when posting evidence is genuinely
absent, the original first-seen time. Malformed, future, and unverified dates
cannot establish age. This includes legacy Lever creation dates with missing
or explicitly unverified provenance. The storage policies never create
source-completion evidence.

Normal synchronization only applies storage eligibility and records
`operator_managed` for maintenance. `scripts/prune_supabase_retention.py`
reads a dry-run report using the service credential. Physical cleanup is
an administrator operation. Scope retirement has its own approval path.

### Retention release and backlog recovery

The normal GitHub workflow is active before release. Pause it and drain
all external writers before either the migration or the merge. Establish
the approved backup or point-in-time recovery checkpoint first. In the
following commands, `ping-production-admin` is a libpq service configured
for the exact production project, its direct endpoint, and the `postgres`
login. Confirm the endpoint and database identity out of band. Keep
credentials in the approved secret store.

After the release owner approves quiescing production:

```bash
set -euo pipefail
repo=Mahmood-Elahi/Ping
workflow=hourly-job-radar.yml
gh workflow disable "$workflow" --repo "$repo"
test "$(gh api "repos/$repo/actions/workflows/$workflow" --jq '.state')" = disabled_manually
for state in requested waiting pending queued in_progress; do
  test "$(gh api "repos/$repo/actions/workflows/$workflow/runs?status=$state&per_page=1" \
    --jq '.total_count')" = 0
done
```

Proceed when the workflow is disabled, the active run list is empty, and
other callers of the sync, retention and retirement RPCs are idle. The
adaptive Workday lane stays disabled. The workflow leaves
`PING_WORKDAY_ADAPTIVE_SCHEDULER` unset, while local operator commands
explicitly leave it false.

From the reviewed PR checkout:

```bash
set -euo pipefail
umask 077
export PGSERVICE=ping-production-admin
export PING_WORKDAY_ADAPTIVE_SCHEDULER=false
unset PING_WORKDAY_REVIEWED_PROFILE
release_dir=$(mktemp -d "${TMPDIR:-/tmp}/ping-retention-release.XXXXXX")
db() { psql -X -v ON_ERROR_STOP=1 "$@"; }
db -c "select session_user, current_database(), inet_server_addr(),
              (select count(*) from public.job_sync_sessions where status='staging') as staging_sessions"
db -v release_phase=before -f sql/20261202_retention_release_verify.sql \
  | tee "$release_dir/pre-migration.txt"
db -Atc "
  select pg_get_functiondef(p.oid) || ';' || chr(10)
         || format('comment on function public.finalize_student_job_source_sync(uuid) is %L;',
                   obj_description(p.oid, 'pg_proc'))
  from pg_proc p where p.oid='public.finalize_student_job_source_sync(uuid)'::regprocedure
" > "$release_dir/finalizer.before.sql"
test -s "$release_dir/finalizer.before.sql"
sha256sum "$release_dir/finalizer.before.sql" > "$release_dir/finalizer.before.sha256"
db -c "
  select oid::regprocedure, proowner::regrole, prosecdef, proconfig, proacl,
         md5(replace(prosrc, E'\r\n', E'\n')) as body_hash
  from pg_proc
  where oid in ('public.finalize_student_job_source_sync(uuid)'::regprocedure,
    'public.maintain_student_job_retention(boolean,timestamptz,integer,boolean,integer,integer,integer)'::regprocedure)
" > "$release_dir/functions.before.txt"
```

Require `session_user = postgres`, `PASS_RETENTION_BEFORE`, zero staging sessions, and the reviewed
pre-migration owner, security-definer configuration, and ACLs. Keep the
rollback files with the recovery record outside the source tree. After
separate migration approval:

```bash
PGOPTIONS='-c lock_timeout=5s -c statement_timeout=120s' db \
  -f sql/migrations/20261202_retention_and_sync_accounting.sql
db -f sql/20261202_retention_release_verify.sql | tee "$release_dir/post-migration.txt"
```

Require `PASS_GUARDED_RETENTION` and zero staging sessions. The migration is one
transaction of function definitions and grants. The public RPC signatures and
result count fields remain compatible. New Python stages sparse rows using
the same staging defaults with old or new SQL. Old Python can still publish
with the new SQL, and its legacy execute request receives SQLSTATE `42501`.
The upgraded scheduled client skips the RPC altogether. The dry-run CLI
requires the new SQL contract. Post-migration verification checks exact body
hashes, login ownership, search paths and service-role execution permissions.

Physical cleanup takes an exclusive transaction advisory lock before
rechecking the approved plan. Finalizers use the shared side and still
serialize per source with the existing retirement lock. Direct retirement
and other administrator writers must remain idle during approved cleanup.
The SQL checks the authenticated login via `session_user`, which keeps
PostgREST service-role calls behind the guard even if they supply a plan.
The approved plan is scoped to one transaction and is consumed on use.

From the reviewed checkout with the production service credential present
for the dry-run subprocess:

```bash
as_of=$(date -u +%Y-%m-%dT%H:%M:%SZ)
plan="$release_dir/retention-plan-$as_of.json"
python scripts/prune_supabase_retention.py --as-of "$as_of" --batch-size 500 > "$plan"
jq '{policy,batch_size,before}' "$plan"
sha256sum "$plan"
```

Review current closure, over-age, protected application, untrusted raw-date
and history counts before authorizing the specific plan hash. Age eligibility
requires a trusted timestamp strictly beyond 60 days, or original discovery
beyond 60 days when posting evidence is genuinely absent. Confirmed closure
takes precedence. Application-linked rows remain protected. A partial wave
resumes with a fresh plan and approval. If approved, execute one batch from
that exact file while writers remain idle:

```bash
printf '%s  %s\n' "$approved_plan_sha" "$plan" | sha256sum -c -
db -v reviewed_plan="$(cat "$plan")" \
  -f sql/20261202_retention_execute_reviewed.sql | tee "$release_dir/cleanup-$as_of.json.txt"
python scripts/prune_supabase_retention.py --as-of "$as_of" --batch-size 500 \
  > "$release_dir/retention-after-$as_of.json"
```

A batch can remove at most 500 canonical jobs and 500 ownership rows per job
category. The RPC rechecks the policy, reference time, batch size and full
dry-run report under the lock. A changed report, absent plan, wrong login,
lock timeout, or SQL error aborts the transaction. Assess the post-batch
counts before separately approving another batch. Cleanup remains manual
after deployment. A job with more owners than a batch allows needs a reviewed
larger limit.

After separate application approval, merge the exact reviewed head using a
merge commit. Leave the workflow disabled until the production application
revision is confirmed and the release owner separately authorizes resuming
the existing schedule. Application deployment can proceed with cleanup
deferred. Pause and drain writers for the first approved manual cleanup.

```bash
gh pr ready 25 --repo "$repo"
gh pr merge 25 --repo "$repo" --merge --match-head-commit "$approved_head"
gh pr view 25 --repo "$repo" --json state,mergeCommit
# Run only after the separate approval to resume the normal schedule.
gh workflow enable "$workflow" --repo "$repo"
```

If the migration fails before commit, PostgreSQL rolls back its DDL. After
commit, the safe database rollback restores the captured finalizer while
keeping the reviewed-plan retention guard installed. Disable the workflow
and drain all writers again before restoring. Keep writers idle during
cleanup if the old finalizer is restored, because it has no shared
retention lock.

```bash
sha256sum -c "$release_dir/finalizer.before.sha256"
PGOPTIONS='-c lock_timeout=5s -c statement_timeout=120s' db --single-transaction \
  -f "$release_dir/finalizer.before.sql"
db -Atc "
  select pg_get_functiondef(p.oid) || ';' || chr(10)
         || format('comment on function public.finalize_student_job_source_sync(uuid) is %L;',
                   obj_description(p.oid, 'pg_proc'))
  from pg_proc p where p.oid='public.finalize_student_job_source_sync(uuid)'::regprocedure
" | cmp "$release_dir/finalizer.before.sql" -
db -v release_phase=rollback -f sql/20261202_retention_release_verify.sql \
  | tee "$release_dir/post-rollback.txt"
```

For application rollback, keep the workflow paused and prepare a reviewed
revert of the merge. Set `merge_sha` to PR #25's reported merge commit and
run these commands from a clean checkout:

```bash
git fetch origin main
git worktree add -b rollback/pr25 ../ping-pr25-rollback origin/main
git -C ../ping-pr25-rollback revert -m 1 "$merge_sha"
git -C ../ping-pr25-rollback push -u origin rollback/pr25
gh pr create --repo "$repo" --draft --base main --head rollback/pr25 \
  --title 'Roll back Ping PR 25' \
  --body 'Restore the previous application release; keep the database retention guard installed.'
```

Revert application code through that reviewed rollback PR. Keep physical
retention interlocked even if older Python resumes. A DDL rollback cannot
recover deleted data. Recover any mistakenly committed deletion from the
approved backup or point-in-time recovery checkpoint into an isolated restore
for review.

Compare recurring sync using `diagnostics.source_sync.payload_rows`,
`payload_bytes`, `over_age_correction_rows` and `heartbeat_writes`, together
with the inserted, updated and unchanged scan counts. Updated now counts
material assignments on existing jobs. Unchanged includes observations
that advance `last_seen_at` without a material change. Compare write volume
and runtime on the same source scopes after date-correction traffic settles.

## Replays

Candidate-profile and freshness behavior have offline replay scripts:

```powershell
.\.venv\Scripts\python.exe scripts\replay_candidate_profile.py
.\.venv\Scripts\python.exe scripts\replay_freshness_v1.py
```

Freshness replay supports `--source`, `--as-of`, `--json-output`, and
`--markdown-output`. Historical records without trustworthy discovery times
are marked `backfilled_at_reference_time`; that must never be presented as an
actual first-observed timestamp.

## API

Start with:

```powershell
.\.venv\Scripts\python.exe main_api.py
```

The current implemented routes include public health route `/`, authenticated
`POST /search`, authenticated `/ws`, `POST /search/check`,
`GET /search/history`, `GET /search/{search_id}`, and authenticated
SQLite-backed `/jobs` routes. There is no fallback credential: missing
`API_KEY` configuration makes operational HTTP routes return 503 and WebSocket
connections close before acceptance. Browser clients use the `api_key`
WebSocket query parameter; non-browser clients should prefer the `X-API-Key`
header. Operational output is not mounted as a public static directory.

Set `ALLOWED_ORIGINS` to an explicit comma-separated list of HTTP(S) origins;
wildcards and values with paths fail startup. `POST /jobs/migrate` also
requires `X-Admin-Key` matching `ADMIN_API_KEY` and remains disabled unless
`ENABLE_API_MIGRATIONS=true`. Keep that endpoint disabled in normal service.
Use generated OpenAPI at `/docs` as the route-level reference. Older examples
of active `/parse` and `/process` HTTP endpoints were removed because those
handlers are commented out.

## Deterministic verification

Run focused tests for changed behavior first, then the full suite when risk or
scope warrants it:

```powershell
.\.venv\Scripts\python.exe -m pytest -q
```

The default command is the supported public offline suite. Pytest deselects
tests marked `private_evidence`; their exact selectors and required local
inputs are recorded in `tests/private_evidence_manifest.json`. Those tests
retain their original assertions and can be run by an authorized operator who
has restored the ignored evidence files:

```powershell
.\.venv\Scripts\python.exe -m pytest -q -m private_evidence
```

Missing private inputs remain hard failures when that category is selected;
they are never converted into passing tests or runtime skips. Historical
validation reports, coverage snapshots, raw provider responses, rankings, and
operator evidence must not be copied into the public repository merely to make
that optional category green.

Documentation/reference checks should confirm:

- exactly `README.md`, `AGENTS.md`, and the four files under `docs/` remain as
  project Markdown;
- all relative Markdown links resolve;
- no removed document is referenced by active source, config, tests, or docs;
- the README/config counts agree with `config/target_companies.yaml`; and
- user-facing branding says Ping while stable technical/historical identifiers
  remain unchanged.

Always finish with:

```powershell
git diff --check
git status --short
```

Do not commit, push, merge, deploy, trigger workflows, or mutate external state
as part of documentation verification.

## Evidence retention

Historical Markdown was consolidated, but reproducibility remains in code,
tests, YAML/CSV/JSON fixtures, SQL migrations, retained runtime artifacts, and
operator-provided evidence. Do not delete recovery configs, candidate/rollback
registries, focused tests, `batch9_*_results.zip`,
`config/job_radar_run_history.json`, or `evidence/` merely because their prose
summary moved to [Roadmap](ROADMAP.md).
