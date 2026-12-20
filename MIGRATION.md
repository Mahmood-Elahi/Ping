# Ping migration

Local branch `migration/go-js`. See the [final report](MIGRATION_REPORT.md). No scan, deployment,
workflow dispatch, remote write, canary, migration or source activation is part of this work.

## Progress

- [x] Audit README, architecture, source contracts, operations, workflow, source, tests, SQL, config and historical rollback records. The detached base was bfaa053. Tag `python-final` (ecfe371) includes the incoming changes to 84 files and four new acquisition/runtime tests and scripts. Untracked private audit data stays outside version control.
- [x] Run public suite on an isolated copy with a seccomp socket filter permitting only AF_UNIX. CPython 3.11.17, pytest 9.1.1, external plugins disabled. 3,429 passed, 842 subtests passed, 11 deselected in 133.50 seconds. All eight inputs listed in tests/private_evidence_manifest.json are unavailable. The manifest refers to the tagged tests.
- [x] Record baseline. 533 unique companies and scopes, 532 active, one parked, 27 discovery only. cloc 1.98 on tracked py/sql files counted 101,804 Python and 6,138 SQL lines. Nine warm single-core samples gave medians of 298.74 ms for dashboard registry + keys, 26.97 ms for 10k HTML conversions and 70.37 ms for 10k finalizations.
- [x] Save deterministic Python examples, compare effective targets, exact keys, scoring, dates and lifecycle.
- [x] Implement bounded transport, retries, health, central finalization and Workday scheduling.
- [x] Implement and replay provider variants and browser protocols. Reconcile dispatch to registry.
- [x] Verify persistence, resume, retention, Sheets and CLI with offline doubles.
- [x] Review deletion manifest and preserve evidence before removing superseded paths.
- [x] Update workflow and docs. Verify clean checkout, tests, race, lint, benchmark and tracked file audit.

## Decisions

Use one Go binary with in-process workers. Node ES modules own Playwright.
No network service between the two. SQL remains authoritative for persisted lifecycle.
No changes to production inputs. Keep private evidence out of tests and commits.

Pin Go 1.27.5, Node 22.23.4 and Playwright 1.57.0. Go modules and npm lockfiles
pin the resolved graph. yaml.v3 reads existing YAML and x/net/html parses employer HTML.
Cascadia evaluates the existing CSS selector dialect including positional selectors.
x/text provides Unicode NFKC and case folding needed by persisted keys.
ncruces/go-sqlite3 preserves the existing local jobs database through database/sql
without requiring a system SQLite or C compiler for normal builds.

## Evidence limits

Offline examples cannot establish current provider health, private history, live integration
permissions, or performance under actual rate limits. Do not enable scheduled collection
on the strength of these tests. Keep the tag and use the original checkout for historical
validators and benchmark reproduction.

## Chronological checkpoints

Earlier open items below describe the state at each commit. The checklist
and final report above reflect the completed offline campaign.

### Registry and authority checkpoint

Both raw production and repaired student targets match all 533 scope keys, health keys
and canonical effective target digests from the tag. Central finalization passes 95
Python decision vectors and independent ownership/accounting tests. Nine exact
identity vectors and six HTML normalizations match. A second instrumented copy of the
public suite passed all 3,429 tests. Its mock sessions supplied the provider corpus
(72 positive, 21 empty, 30 invalid), supplemented by Apple, ClearCompany and browser
examples using tagged test helpers. No private responses are used. Provider replay is
still pending. Fake response URLs in these tests may be generic or missing, unlike real
HTTP responses. Verify request routes separately and retain explicit redirect tests.

### Transport and first five adapters

The mock recorder now prefers actual text for HTML and streamed bodies, and actual
decoded objects for JSON doubles with empty text. Repeated instrumented suite passed
3,429 tests. Selected explicit streamed compact Greenhouse + detail cases, including
both ordinary and templated Waymo links. Corpus now has 74 positive, 23 empty and
31 invalid examples. Focused replay passes Greenhouse, Lever, Ashby, SmartRecruiters
and Workday. Tests cover provider holds, retry accounting, cancellation-aware pacing,
health progression and a 2,000-job facet traversal with a mandatory root recheck,
one discarded traversal and repeated mutation. Full provider replay is deliberately
red until every remaining family is registered.

### Eighteen families

Focused replay passes the first five plus Apple, Oracle Recruiting, Eightfold,
BambooHR, ClearCompany, HiBob, StartDate, BeeSite, UKG Pro, mCloud, Cornerstone,
ADP and Dayforce. For ClearCompany, Amazon and Exalead the original test doubles
omitted response.url. Replayed the same bodies through Python with the actual
request URL as response.url and retained the old mock health in the corpus.
Identity checks bind both ADP variants, Dayforce site-info and the independent
official employer evidence. Missing structured locations and transient details
remain separate outcomes. Broader pagination and detail tests are pending.

### Employer APIs, keyword search and legacy candidate feeds

28 of 43 reviewed dispatch families now pass focused replay. Shopify checks both
React Router and RoleBrowser hydration against the canonical listing, mount and
visible role prefix. XML uses encoding/xml with direct-child fields, no directives
or entity expansion, optional same-run official listing counts and continuation
checks. ByteDance test responses used a literal body of "json" with a separate
decoded payload. The replay stores the actual payload from the tagged helpers.
Keyword exhaustion on Google, Amazon, IBM and Meta cannot prove employer scope.
Exclude unverified IBM ownership at the scanner boundary. HawkSearch has no
activation proof. No source or SQL file has been changed.

### Embedded data and employer-specific listings

36 families now pass selected replay. All eight public JSON and eight embedded
variants have at least one recorded positive case. The redirect test double now
surfaces real cross-host changes, retaining the known generic jobs.test sentinel.
Paycor and PeopleSoft preserve unreadable inventory, and the latter checks
site, job, sequence and return route. Jobvite requires an exact tenant link and
range. Deel binds ItemList positions and organization to detail schema.
Remaining dispatch work covers Phenom, Avature, iCIMS, SAP SuccessFactors,
TalentBrew, static listings and the browser worker. Expand coverage after
dispatch, including multi-page mutations, partial data and reviewed profiles.

### HTML pagination and portals

40 dispatch families pass their selected provider examples. Phenom, Avature,
iCIMS and TalentBrew cover embedded state, Jibe, legacy and counted pages.
The harness now also passes through duplicate query parameters in the Jibe
final URL fixture. Controls, ranges, visible totals and the five TalentBrew
counters are checked for consistency. A new instrumented run of the tagged
public tests, still restricted to Unix sockets, passed 3,429 tests and 842
subtests in 142.26 seconds. It captured additional provider, scoring, time,
lifecycle, persistence and presentation examples for comparison. These raw
records are temporary. Only reviewed deterministic public examples belong
in the repository.

### SAP SuccessFactors

41 families pass focused replay. The 44 repaired student RMK profiles divide into
22 baseline, nine first-stage reviewed and 13 second-stage reviewed contracts.
Tests enforce exact contract selection and reject drift before transport. The
two sealed profile JSON files are copied byte for byte for Go embedding. Move
the originals at cleanup. The geographic scalar labels and supplemental locale
menus come from the tagged adapter constants. Added 29 public replays covering
reviewed pagination, table/cell shapes, columnized location projection and
canonical detail matching, the 0-to-2 page sequence, caps, and Scotiabank
before and after adding its reviewed marker. One captured adapter returned
a row that the Python finalizer then rejected. Verify both stages independently.
Replay now checks recorded inventory and health wherever supplied.

### Static HTML

42 families pass focused dispatch tests. All 24 static and four rendered
production configurations pass the common static parsing preflight.
66 additional mock replays exercise link grouping, tracking parameters,
fallback identity, title conflicts, tags, JSON-LD, approved hosts, pagination,
challenge pages, truncation and the four sealed Etsy/Radancy profiles.
Independent tests change the first page during both traversals of each
counted board and require a non-authoritative result. An original browser
double raising AdapterError before a response is modeled as a nonretryable
transport rejection in the static harness. Browser-level failures have their
own protocol tests.

### Browser and provider dispatch

All 43 reviewed families have a passing positive example. 223 provider cases
now exercise Go, including the browser replay. The worker protocol is in
docs/BROWSER_PROTOCOL.md. Go validates frames, accounts dispatches and checks
the resulting document. Node reuses the browser and isolates contexts. Browser
tests use in-memory Playwright routes and a process-wide socket filter. The
host workspace sandbox also denies Linux shutdown on Unix sockets, so
Chromium tests run outside it with the independent filter still in force.
Four Node tests passed. The current Go suite passed in normal and race modes.
The LinkedIn path, orchestration and broader contract coverage remain open.

### Ranking and selection

The profile and ordered domain rules come from the production YAML. Go translates
the three Boolean alphanumeric boundary tests to RE2 without changing the stored
patterns. Golden replay passed 330 education outcomes, 225 locations, 292 exclusions,
60 preference explanations, 164 student scores, 267 general scores and 36 ranked
lists. The general scores use captured job inputs with a fixed keyword and location
query plus nine explicit boundaries evaluated at the tag. Other examples are
captured public test calls, using 2026-12-18 UTC when no reference time was
provided. Ranking preserves the relocation-disabled profile variant and rejects
missing lifecycle annotations. Greenhouse, Ashby and selective detail requests
now share the student signal and location rules. Standalone lifecycle and
retention testing remains open.

### Lifecycle and dates

139 reconciliations, 98 normalized dates, 98 posting annotations, 97 trusted
timestamps, 95 unverified-date decisions and 54 retention ages agree with the
tag. Cases preserve the original freshness schedule where it differs from
production. Reconciliation tests compare every field of state, transitions,
current and historical annotations, summaries, date failures and counters.
Repeated calls do not mutate prior state. Additional tests cover conflicting
owners, malformed scopes, invalid configuration, stale versus persisted jobs
and the microsecond after the 60-day boundary. Reject removal thresholds below
two complete scans even in custom configs to enforce the repository rule.

### Orchestration

Six HTTP workers by default, ordered aggregation, isolated cookies and a serial
browser consumer. Workday recovery protects warm boards, rotates a proven
candidate when gated, and admits at most 16 expired boards. Adaptive admission
requires a locally approved digest and two reviewed runs. The tag approves no
profile or post-pause board. No new approval is granted. Greenhouse backpressure
is shared. Coverage, protected keys, and public receipts derive from actual
results and physical dispatches. Five reviewed parent mappings are loaded.
Four belong to the older CSV universe (205 direct, 209 total of 246).

Targeted race tests passed for aggregation, cancellation, per-source containment,
shared holds, profile rejection, recovery ordering, partitioning, mapping and
receipt redaction. A supplementary recorder applied during earlier investigation
wrapped a static method incorrectly and caused 53 instrumentation errors. Its
affected output is excluded. The baseline and original successful capture remain
the reference. No further baseline execution is needed.

### Persistence and recovery

Go calls the existing PostgREST tables and staging RPCs. Jobs are merged per
scope, sparse staged rows retain numeric byte representation, and age exclusions
protect observed IDs. The application retention RPC always plans with execution
disabled. Scan synchronization never invokes retention or retirement. Bounded
keyset reads include owner rows. Retry, receipt reconciliation, UUIDv5 sessions,
read-back, four-day replay window and 75-minute writer leases run in Go.
Targeted race tests passed including 40 tracked payload and seven bounded chunk
cases from the original capture, permanent failure and abort, simulated lost
finalize response, duplicate receipts, changed scope, corrupt journal, live
lease, interrupted upload and publication failure. Service tests use in-memory
HTTP handlers. No SQL or production credentials used.

### Dashboard presentation

Go replaces gspread. golang.org/x/oauth2/jwt handles the service-account
assertion, expiry and token reuse. The service account cannot choose the token
endpoint. Protected managed sheets abort the whole operation before writes.
Only the ten named tabs are cleared. Updates are bounded RAW batches, and the
final System Status row follows successful formatting. Ambiguous creation
failures have no retry. HTTP diagnostics omit upstream bodies and credentials.

Focused race tests passed for all configured company and brand assignments,
44 job, three company and six status examples and an entire 154-operation
formatting batch from the existing public capture. The test retains the
worksheet IDs and grid dimensions instead of test object addresses. An
ephemeral local key and in-memory OAuth and Sheets handlers cover publication,
credential use, retry boundaries and protected worksheets.

### Search outputs and local persistence

Search and the student subcommand use the existing jobs/jobsearch.db schema.
The dashboard has no SQLite dependency at runtime. A single INSERT with an
existence check preserves URL-first deduplication and the title/company fallback
under concurrent use. Report files use private temporary files and atomic
renames. Diagnostics reuse the scanner's decisions before per-company limits.

Focused race tests passed across database reopen, aliases, raw JSON metadata,
missing required fields and duplicates. Tagged scope-expansion, education and
defense examples also passed. The first cap fixture lacked valid identity, so
the finalizer correctly rejected its rows. The corrected test uses distinct
owned records. CSV column order, counts, reported total, failure JSON and
Markdown escaping passed.

### CLI and end-to-end recovery

The Go command now runs validate, preflight, student, dashboard, search,
linkedin and retention. CLI tests reject incompatible resume, time and
mutation flags. The original dry-run plans, general search limits, managed
dashboard output and local database split are preserved. The ranked review
file excludes stale jobs that only qualify for New Jobs through recent
discovery. The job scoring pass is shared by the two projections.

The integration test uses a synthetic Greenhouse page, PostgREST journal and
Google HTTP doubles. Two observations, one ranked job, a protected-sheet
failure, preserved scan counters, release and resume gave one acquisition,
one finalize, two health writes and one publication. Public events and
acquisition receipts contain no job text or credentials. Targeted race tests
passed, including audit isolation and offline command validation. The live
path and any journal from a different revision remain untested by design.

LinkedIn uses a separately authorized Node worker with built-in .env parsing.
It has cookie bundle, session, profile and form login paths. A challenge
fails closed. Privacy uses isolated contexts and restricted resource origins
in place of legacy browser fingerprint alterations. No automatic challenge
handling. The dedicated command retains the sync output label and filters.
Three route-only Chromium tests and focused Go race tests passed for
credential boundaries, expanded DOM, URL checks, linked job data, partial
failure, both CLI output labels, links-only mode and local deduplication.
This adapter has synthetic HTML fixtures and tagged mock CLI expectations.
The original repository had no replayable authenticated page recordings.

### Workflow and offline boundary

The production schedule, concurrency key, job name, inputs, secrets, checkout,
cache, upload pins and receipt retention are preserved. Verified the two new
setup action tags against upstream Git refs. Added a secret-free PR test job.
The dashboard logs to a private file. A separate Go command revalidates the
report against the production roster and emits fixed labels and counts.
The public summary is intentionally smaller than the tagged diagnostic
renderer. Failure events use nulls for unavailable observations. A Go scanner
keeps the ten credential patterns, binary filter, size limit and history mode.
One-off redaction stays at the baseline tag.

golang.org/x/sys/unix supplies Linux syscall numbers, seccomp structures and
prctl for the offline launcher. The filter denies Internet sockets and
io_uring during tests, including browser subprocesses. Targeted race tests
passed for this boundary, forged reports, scanner redaction, Workday dispatch
accounting on early failure, duplicate checkpoints and guarded retirement RPC
arguments. Go staticcheck, ESLint and actionlint passed after correcting
deprecations and lint findings. Workflows were only linted locally.

### Last contract review before removal

Found a gap in PCSx receipt and shared budget handling. Eightfold now records
each traversal separately, expands only for a reachable total, observes the
shared 1,000-page ceiling and tracks up to two physical attempts per page.
The original three adapter examples passed. Six targeted cases passed for
the historical terminal fixture, retry, replacement, repeated mutation,
unreachable total and missing count. The legacy fixture predates expansion
fields. The test checks the added projection separately.

Restored the scheduled preflight guards for exactly 533 sources and five
mappings. A synthetic credential test passed, including failure on a missing
mapping. A source health failure after a non-durable commit patches the
existing scan without losing its counters. Confirmed with an HTTP double.
The durable path keeps the sealed input and releases the lease on error.

### Approved removal set

DELETIONS.csv enumerates 281 interpreter sources including the historical
test harness, four environment and packaging files, and two profiles moved
byte for byte. The manifest matches the tracked removal set. Checks against
python-final found no edits to the original sources, config, reports, SQL or
tests. Keep public evidence, all 57 rollback records and the private evidence
manifest. Historical one-off analysis and activation procedures remain
available from the tag. Local cleanup covers only interpreter caches in
src, scripts and tests, the repository pytest cache, and the temporary
migration workspace. Untracked audit material and generated user outputs
remain outside this work.

### Runtime cutover

Removed the reviewed set in a41b77c and cleared 84 ignored bytecode files
and the local pytest cache. The tracked interpreter audit returned no paths
(grep status 1). The preserved SQL, registry, fixtures and rollback files have
no baseline diff. Updated setup, commands, architecture, operations, attribution,
source authority references, ignore rules and line endings. Historical runbook
procedures are available at python-final. Final checkout verification follows.

### Fresh checkout verification

A local clone of 3fea333 installed from the lockfile. The first npm cache
lookup was missing Playwright tarballs. After a dependency-only install,
offline npm ci succeeded. The complete socket-isolated verification script
passed on its single run. Go reported 69 top-level tests plus 241 subtests
under the race detector. All seven Node tests passed. No test was skipped.
The small cmd/ping executable has no package-local tests. Validation and
dry-run exercised its entry point. Staticcheck, actionlint, ESLint, Prettier
and baseline diff checks passed. A separate empty-cache check found that
module download alone omits the test dependency of yaml.v3. The installation
instructions and test workflow now populate it with go mod tidy -diff.
Verified both preparation and disconnected tidy with a local module proxy.
The production build only needs go mod download.

### Completion

Code-only cloc totals fell from 107,942 to 28,164 including unchanged SQL.
Single-core Go medians were 79.982 ms for the registry, 12.364 ms for HTML
and 4.224 ms for metadata authority. Node's warm intercepted render and
release median was 71.399 ms without a paired baseline. The final public
suite includes 2,923 JSONL records. No private or live parity is inferred.
All 287 manifest entries match the no-renames deletion diff. The local
branch retains the baseline tag. The initial untracked audit directory is
untouched. See MIGRATION_REPORT.md for commands, coverage, exclusions,
measurement boundaries and the history.
