# Operating Ping

Run commands from the checkout root. [Setup](../README.md#quick-start)
installs the versions in `go.mod`, `.nvmrc` and `package-lock.json`.
Go and Node are the application runtimes. Browser collection requires the
matching Playwright browser and native OS libraries. Run the Go executable
with `node` on PATH and the `browser/` and `review/` directories available.
The pinned Node version may print an experimental warning for its built-in
SQLite driver during local saves.

## Command safety

| Command under `build/ping` | Network | Writes |
|---|---|---|
| `validate` | None | None |
| `preflight` | None | None. Reads the configured credentials file |
| `search`, `linkedin`, `student` or `dashboard` with `--dry-run` | None | None |
| `search KEYWORDS` | Selected providers | SQLite and local results |
| `linkedin KEYWORDS LOCATION` or `linkedin --job-url URL` | LinkedIn | Local JSON |
| `student` | Employer boards and Supabase | Local results, SQLite and Supabase |
| `dashboard --audit` | Employer boards | Local results only |
| `dashboard --skip-sheets` | Employer boards and Supabase | Local results and Supabase |
| `dashboard` | Employer boards, Supabase and Google | Local results, Supabase and managed tabs |
| `dashboard --resume-sync UUID` | Supabase and optionally Google | Existing sealed synchronization and publication |
| `retention` | Supabase | Plan only |

Only use external paths with separate authorization. In particular, audit
mode contacts employers. A search limit bounds retained jobs and cannot
prove completeness. Use `build/ping COMMAND --help` for flags. Command
exit codes are 0 for success, 1 for operational failure and 2 for usage.
Individual source failures are captured in coverage and can coexist with
a successful process.

## Offline validation

`node scripts/verify.mjs` requires Linux amd64 or arm64, seccomp,
a race-capable Go toolchain with a C compiler, Git, Node and the cached
dependencies and browser. It builds a launcher that denies non-Unix sockets
and io_uring, then checks dependency consistency, formatting, vet, builds,
tracked credential shapes, registry integrity, dry-run, JavaScript syntax,
Go race tests and Node tests. Results are in `build/go-test.jsonl` and
`build/node-test.tap`. CLI tests build temporary Go executables. Each suite
runs under the socket filter.
The provider suite uses synthetic HTTP transports and intercepted browser
routes. No credential, application database or provider access is needed.

For example, after building the launcher, select a contract with

```sh
build/offline go test -race ./internal/ping -run '^TestDashboardTransaction$'
build/offline node --test browser/worker.test.mjs
```

`go run ./cmd/check-secrets` scans tracked and non-ignored untracked
files up to 8 MiB. Use `--tracked` for the index file list or `--history`
to additionally inspect local reachable objects. Findings contain paths
and counts. No files are modified.

## Configuration

`config/target_companies.yaml` is the production registry.
`company_careers_reliability_repairs_v1.yaml` supplies full replacement rows.
Each company maps to one group in `company_industries.yaml`. Reviewed aliases
come from `company_parent_source_mappings.yaml`. Candidate, canary, rollback
and historical files stay separate. Follow [source contracts](SOURCE_CONTRACTS.md)
before proposing changes.

`search` defaults to LinkedIn, Remote, full-time, mid-level and three jobs.
Supply `--scrapers linkedin company_careers` for both. The limit is divided
between selected scrapers with a minimum of one. The historical library
defaults in `jobsearch_config.yaml` do not override CLI defaults.
`student` and `dashboard` use Canada, United States and Remote by default.
Use `--candidate-profile` and `--freshness-config` to override the two
policy files. `--as-of` requires a timestamp with an offset. Resume uses
the original timestamp. `--include-new-grad` is a deprecated compatibility flag.

Export service settings in the parent environment. See
[.env.example](../.env.example). Use an HTTPS project root for `SUPABASE_URL`
and a backend-only `SUPABASE_SERVICE_ROLE_KEY`. `GOOGLE_SHEET_ID` selects a
spreadsheet shared with the service account. `GOOGLE_CREDENTIALS_PATH` points
to a private JSON file. `NEW_JOB_WINDOW_DAYS` defaults to seven. Never
store credentials in the registry or pass service keys to the browser.
Only the LinkedIn worker reads LinkedIn settings from an optional local
`.env`. It supports a cookie file, `LINKEDIN_LI_AT`, Chromium profile or
username and password. Challenges stop the session. See
[the browser protocol](BROWSER_PROTOCOL.md).

## Manual dashboard

`hourly-job-radar.yml` runs only by manual dispatch. Scheduled scraping is disabled.
It retains the Hourly Job Radar name, 60-minute timeout and `job-radar-hourly` concurrency
group. CI checks the production count of 533 and five parent mappings,
prepares a mode-restricted service account file, and uses `--durable-sync`.
It never schedules retention. The separate offline job receives no service
secrets. A successful offline run cannot authorize a production launch.

Regular stdout and stderr stay private. The worker process has no GitHub
command file variables. `PING_PUBLIC_REPORT_PATH` points to a pre-created
temporary JSONL file. The Go `ci-report` command supplies the exact registry
roster to `scripts/ci-report.mjs`, which checks names and uses fixed labels
and bounded counts. The `scripts/dashboard-ci.mjs` workflow steps keep the
raw logs private and send only this output to the log and step summary.
Search for `Ping report: Source failure`. Unknown and unobserved details
must remain unknown. A failed stage may leave an incomplete report.
The final cleanup removes private logs, credentials and sidecars.

`PING_ACQUISITION_RECEIPTS` names a new file in runner temp. The only
uploaded artifact is `ping-acquisition-<run_id>-<run_attempt>`, retained
for 30 days, including on failure. Require sequence numbers beginning at
one, a complete configured roster, matching key and config digests, and one
terminal per slot before comparing attempts. Count only explicit absence
authority. Compare pre-scan and post-persistence cooldowns independently.
Dispatch counts measure calls started. A response, completed enumeration
and an authoritative inventory are separate observations. Missing or torn
rows are unknown. Resume performs no acquisition.

The acquisition summary distinguishes configured, represented, selected,
invoked, deferred and authoritative counts, plus physical Workday posts.
A null count means unavailable. The optional
`PING_WORKDAY_RECOVERY_IDENTITY_GATE=true` adds version 2 recovery counts.
An expired cooldown enters the recovery queue with at most 16 admissions.
`PING_WORKDAY_ADAPTIVE_SCHEDULER=true` requires a release-approved
`PING_WORKDAY_REVIEWED_PROFILE`. This revision authorizes no profile or
post-pause trial. Leave the setting disabled. See
[the cooldown policy](ARCHITECTURE.md#source-health-and-cooldown).

## Resume dashboard synchronization

The durable path requires the exact `GITHUB_SHA` and original `GITHUB_RUN_ID`.
It reads back the private journal before any staging. A non-complete journal
blocks new durable collection. Check the status, creation time, writer lease
and original run in `dashboard_sync_recovery` using a separately authorized
read. Keep its payload private.

- An `uploading` journal has no sealed inputs. Confirm the writer ended and
  there are no sessions or receipts for the scan before any approved cleanup.
- For `pending`, drain other writers. Use the same revision and configuration,
  including the Sheets destination, limits and Workday settings. Supply
  `resume_scan_id` in a separately authorized dispatch of that revision.
  Use the original release for journals created before migration.
- Resume requires a free or expired 75-minute lease and a journal less than
  four days old. Missing chunks, changed settings, bad checksums, duplicate
  receipts and incompatible ownership require review. Keep the seven-day
  receipt history intact while work remains pending.
- Recovery reuses deterministic scope sessions, skips committed receipts,
  persists frozen health rows, reads current dashboard data and retries
  publication. Completion marks the journal complete and the database
  deletes the input chunks. A publication failure preserves scan counters.
  Review a partial Sheets update before retrying. Sheets writes across
  multiple calls are not atomic.

## Outputs and retention

Local company files under `jobs/` or the requested output directory include
`company_careers_coverage_*` (JSON, CSV and Markdown), `company_careers_ranked_*`
(JSON and CSV), `company_careers_failures_*` and, for students,
`student_search_diagnostics_*`. Dashboard and audit runs also produce
`job_postings_*`. Search and student commands use `jobs/jobsearch.db`.
Review coverage even for an empty ranked file. An incomplete source can
still contribute useful positive observations.

The [SQL migration order](ARCHITECTURE.md#persistence-boundary) and existing
RPC interfaces are unchanged. Use separate approval and a backup for any
database operation. A scope upload is bounded to 200 rows and 524,288 bytes
per chunk. Absence needs two complete authoritative observations by default.
Registry removal never retires a scope.

`retention --as-of TIMESTAMP --batch-size 500` requests a plan with
`p_execute=false`. It requires `admin-reviewed-plan-v1`. The app has no
retention execution flag. Keep execution and scope retirement in separately
reviewed administrative procedures. Preserve linked applications, active
journals and exact rollback evidence. The default policy uses 60 days for
job age and seven days for sync history. Treat staleness as an output filter.
Historical deployment, recovery and rollback runbooks remain at
`python-final:docs/OPERATIONS.md`. Use the SQL contracts in the checked-out
revision for any future operational review.
