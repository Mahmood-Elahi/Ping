# Ping

_New roles. Less noise._

Ping is a target-company job-discovery system that scans LinkedIn and direct
employer career sites, normalizes postings, ranks relevant roles, and reports
source coverage separately from search results. That separation is deliberate:
an empty result is not treated as proof that an employer has no open roles.

## What Ping does

- Runs LinkedIn and direct company-careers acquisition from one pipeline.
- Dispatches a YAML registry to 41 active platform keys covering common ATSs
  and reviewed custom sources.
- Normalizes source records while retaining stable provider identity and source
  diagnostics.
- Separates source completion, role relevance, candidate preference,
  freshness, urgency, and lifecycle decisions.
- Writes ranked jobs plus explicit coverage and failure artifacts.
- Optionally persists student-role lifecycle state in Supabase and publishes
  managed Google Sheets views.
- Fails closed when source identity, scope, pagination, terminal evidence, or
  inventory accounting is ambiguous.

The checked-in production registry currently contains 533 canonical companies,
533 configured sources, and 533 logical source scopes. Those are configuration
counts. Live health and completeness require separate evidence.

## Safety model

Every direct source produces observations; only the central finalizer decides
whether they prove a complete authoritative inventory. A request or page limit
is a safety bound, never terminal evidence. Partial and discovery-only runs may
add or refresh jobs, but they cannot advance absence-based lifecycle removal.

A source may be activated only after exact employer/source identity, source
scope, stable job identity, authoritative terminal evidence, complete inventory
accounting, deterministic fixtures, and a bounded non-persistent canary all
pass. `PASS_COMPLETE` is the only generally activation-eligible canary result.
See [Source Contracts](docs/SOURCE_CONTRACTS.md) before changing any source.

## Quick start

Use Go 1.27.5 and Node.js 22.23.4 from the checkout root.
Go coordinates concurrent collection, HTTP, lifecycle and Supabase. Node.js
ES modules handle Playwright, eligibility, ranking, local SQLite, reports and
Sheets publication through [JSONL workers](docs/BROWSER_PROTOCOL.md).
Keep the checkout available to the executable. Even offline profile
validation uses Node.

```sh
go mod download
go mod tidy -diff
npm ci --ignore-scripts --no-audit --no-fund
go build -o build/ping ./cmd/ping
build/ping validate
build/ping dashboard --dry-run
build/ping search "Software Engineer" --scrapers company_careers --dry-run
```

After dependency installation, these checks run offline without credentials.
For browser collection or the full test suite, install the pinned browser
and its OS libraries during setup. On Linux x86-64 or ARM64 run

```sh
./node_modules/.bin/playwright install --with-deps chromium
node scripts/verify.mjs
```

The test launcher restricts sockets to local Unix IPC and fails if it
cannot install the filter. The race detector requires a C toolchain.
See [Operations](docs/OPERATIONS.md) for command effects and recovery.

## Configuration and credentials

Export only the integration variables you need. [.env.example](.env.example)
lists the names. The LinkedIn worker can also read a local `.env`.
Keep the Supabase service role and Google credentials private.

The production input is [target_companies.yaml](config/target_companies.yaml)
with reviewed reliability repairs. The 533 rows include 532 active sources,
27 of them discovery-only, and one parked manual review. Candidate and
rollback files stay outside normal dispatch. Use `build/ping validate` to
inspect the registry without contacting employers.

## Outputs

Commands write generated artifacts under `jobs/` or `output/`, including:

- normalized job JSON;
- ranked JSON and CSV;
- coverage Markdown, CSV, and JSON;
- source failure and student-search diagnostic JSON.

The search CLI also deduplicates postings in `jobs/jobsearch.db`.

Coverage states distinguish successful matching, successful no-match,
incomplete/manual coverage, technical failure, cooldown skip, and parent-source
coverage. Always review coverage alongside ranked jobs.

## Student dashboard

The opt-in dashboard scans configured sources, ranks eligible student roles,
performs source-scoped staged synchronization to Supabase, and publishes the
managed Sheets tabs `New Jobs`, `Active Jobs`, `Companies`, `System Status`, and
six industry views. The manually maintained `Applications` tab is never
managed by Ping.

Apply `sql/supabase_schema.sql` for a clean database or the ordered migrations
listed in [Architecture](docs/ARCHITECTURE.md) under separate authorization. Verify with `--dry-run` before
any external operation. Normal updates can mutate Supabase and Sheets; see the
operations safety table before running them.

## Authoritative documentation

- [Architecture](docs/ARCHITECTURE.md) — data flow, components, persistence,
  lifecycle, and incremental-crawl design.
- [Source Contracts](docs/SOURCE_CONTRACTS.md) — mandatory identity, scope,
  completeness, activation, rollback, and retirement rules.
- [Operations](docs/OPERATIONS.md) — setup, configuration, commands, outputs,
  dashboard operation, and deterministic verification.

The [migration report](MIGRATION_REPORT.md) records the baseline, parity
samples, test environment and limits of the offline evidence.

Codex sessions must also follow [AGENTS.md](AGENTS.md).

## Attribution

Ping began as an extension of the open-source
[JobSearch-Agent](https://github.com/sreekar2858/JobSearch-Agent) project by
`sreekar2858`, through the upstream RoleRadar project. This repository retains
that attribution and the inherited GNU General Public License v3.0 in
[LICENSE](LICENSE); package metadata identifies it as `GPL-3.0-only`. No
third-party material is relicensed by this statement.

See the [Jobseek adaptation notice](docs/JOBSEEK_ATS_ADAPTATION.md) for the SmartRecruiters attribution and MIT license.
