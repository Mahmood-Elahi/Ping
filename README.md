# Ping

[![Go](https://img.shields.io/badge/Go-1.27.5-007D9C?logo=go&logoColor=white)](go.mod)
[![JavaScript](https://img.shields.io/badge/JavaScript-ES_modules-323330?logo=javascript)](internal/review)
[![Node.js](https://img.shields.io/badge/Node.js-22.23.4-417E38?logo=nodedotjs&logoColor=white)](.nvmrc)
[![Playwright](https://img.shields.io/badge/Playwright-1.57.0-2EAD33)](package.json)
[![Supabase](https://img.shields.io/badge/Supabase-PostgREST-1C4938?logo=supabase)](internal/ping)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-SQL-4169E1?logo=postgresql&logoColor=white)](sql)
[![GitHub Actions](https://img.shields.io/badge/GitHub_Actions-Offline_CI-2088FF?logo=githubactions&logoColor=white)](.github/workflows/offline.yml)
[![License](https://img.shields.io/badge/License-GPL--3.0--only-555555)](LICENSE)

**New roles. Less noise.** Ping is a job discovery CLI that collects postings concurrently in Go, uses JavaScript to rank roles against a candidate profile, and tracks which employer inventories were complete enough to update job status.

[Overview](#overview) · [Core Features](#core-features) · [Architecture](#architecture) · [Metrics](#metrics) · [Technical Highlights](#technical-highlights) · [Validation](#correctness-and-validation) · [Layout](#repository-layout) · [Setup](#setup) · [Running Ping](#running-ping) · [What I Learned](#what-i-learned) · [Future Work](#future-work)

## Overview

An empty shortlist can mean that no roles matched, that a board had no openings, or that its second page timed out. Ping produces two outputs so the reader can tell which happened. The ranked list explains why roles surfaced. The coverage report records what each source actually returned and where collection stopped.

This distinction also controls persistence. If page one contains a new internship and page two fails, Ping can surface the internship. The missing page cannot count against the jobs last seen there.

## Core Features

- **Concurrent acquisition.** A bounded pool of Go workers collects employer boards through applicant tracking system (ATS) adapters, including Workday, Greenhouse, Lever, Ashby and SAP SuccessFactors. Playwright handles rendered pages and LinkedIn.
- **Explainable ranking.** JavaScript evaluates education, location and role eligibility separately from preference scores. Student searches also apply freshness and posting-date policies.
- **Job lifecycle.** Stable provider IDs and per-source ownership preserve a role across overlapping inventories. A temporary collection failure cannot close a job.
- **Automated reporting.** Generate ranked JSON and CSV, coverage reports, failure diagnostics and local SQLite history. An optional dashboard synchronizes Supabase and publishes ten managed Google Sheets views.

## Architecture

```mermaid
flowchart TD
    A[Registry, profile and freshness policy] --> B[Go CLI and scheduler]
    B --> C[Go HTTP adapters]
    B <-->|JSONL| D[Node.js and Playwright]
    C --> E[Go inventory finalizer]
    B -->|Browser observations| E
    E --> F[Coverage and source health]
    E --> G[Go job and lifecycle processing]
    G <-->|JSONL| H[JavaScript eligibility and ranking]
    H --> I[Reports and SQLite]
    G -->|Sealed dashboard inputs| J[Staged Supabase sync]
    J --> K[(PostgreSQL)]
    K -->|Read dashboard rows| L[JavaScript worksheet projections]
    L -->|Validated by Go| M[Google Sheets]
```

[The scanner](internal/ping/scanner.go) defaults to six HTTP workers and serializes browser work. Each source has its own session. Workers can finish in any order, while Go assembles results in registry order. A provider error stays local to its source. Missing review decisions stop the pipeline before synchronization.

Go starts the [browser](internal/browser/worker.mjs) and [review](internal/review/worker.mjs) workers as subprocesses. Versioned, newline-delimited JSON (JSONL) frames carry request IDs over standard input and output. Diagnostics use standard error. Go owns deadlines, cancellation and process shutdown.

| Worker | Request / response ceiling | Contract |
|---|---|---|
| Browser | 1 / 20 MiB | One operation at a time. Numbered dispatch events account for work before the final reply. Each session gets an isolated browser context. |
| Review | 16 / 20 MiB | Up to 256 jobs per batch with a 2 MiB target and 60-second exchange deadline. Go validates returned positions before joining scores to jobs. |

## Metrics

### Registry and replay

Run `build/ping validate` to inspect the [production registry](config/target_companies.yaml) without network access.

| Measure | Count | Interpretation |
|---|---:|---|
| Companies / configured sources / scopes | 533 / 533 / 533 | Five parent mappings add coverage labels without dispatching more requests |
| Active sources | 532 | Includes 27 discovery-only rows. One additional source is parked for manual review |
| [Supported adapter families](internal/ping/adapters.go) | 43 | 41 platform keys in active use. HawkSearch and source XML have offline coverage only in this registry |
| [Golden records](internal/testdata) | 2,923 | 25 JSONL files, including 223 provider examples |

These counts describe configuration and test inputs. A run must separately establish how many sources were invoked, returned jobs, completed enumeration and had authority to reconcile missing jobs.

### Python migration

The migration moved scheduling, network I/O and persistence to Go and brought browser automation and review policy together in JavaScript. The Python baseline at `ecfe371` contained **107,942** code lines. The current implementation contains **33,229** including tests, tools and SQL, a **69.2% reduction**. Both measurements use cloc 1.98, excluding blank lines, comments, data, manifests, workflow YAML and dependencies. Retiring historical validators and consolidating tests contributed to the reduction.

| Current code | Lines | Share of Go and JavaScript |
|---|---:|---:|
| Go | 20,263 | 74.8% |
| JavaScript | 6,828 | 25.2% |
| SQL | 6,138 | Excluded from runtime language split |

### Historical microbenchmarks

| Workload | CPython 3.11.17 | Go 1.27.5 | Speedup |
|---|---:|---:|---:|
| Load repaired registry, apply student settings and derive health keys | 298.740 ms | 79.982 ms | **3.74×** |
| Convert 10,000 HTML fragments to text | 26.970 ms | 12.364 ms | **2.18×** |
| Evaluate 10,000 authoritative-total decisions | 70.370 ms | 4.224 ms | **16.66×** |

The migration measurements used Linux amd64 on the same AMD Ryzen 7 7800X3D, pinned to CPU 2 with Internet sockets disabled and `GOMAXPROCS=1` for Go. Each number is the median of nine sequential single-workload samples after one warm-up. Runs took place at different times and excluded build time.

The last comparison measures Python metadata normalization against Go evidence checking and result construction for 20 jobs matching a declared total of 20. It excludes full inventory accounting and database finalization. These isolated timings do **not** measure end-to-end scraping, browser speedup or production parity.

<details>
<summary>Benchmark inputs and Go replay</summary>

The historical Python harness materialized each result list and used `timeit.repeat(fn, number=1, repeat=9)` after warm-up. The HTML input was `<p>R&amp;D   Intern</p><br>Calgary`. Each authority decision started with fresh metadata, validated identity, a complete scan, `authoritative_total` evidence and a `reported_total_reached` stop.

After [setup](#setup) and offline verification, run the [registry](internal/ping/registry_test.go) and [conversion and authority](internal/ping/finalize_test.go) benchmarks on a host with CPU 2 available. Discard the first measurement per workload.

```sh
GOMAXPROCS=1 build/offline taskset -c 2 go test ./internal/ping \
  -run '^$' -bench=. -benchtime=1x -count=10
```

</details>

## Technical Highlights

### Proving inventory completeness

Each adapter binds an employer to a reviewed host, tenant or board, allowed application destinations and an explicit scope. It records stable job IDs, raw counts, item failures and terminal evidence separately from optional description retrieval. A known ID with an unreadable detail page can still protect an existing job.

[Central finalization](internal/ping/finalize.go) checks identity, unique inventory, rejected rows and terminal evidence. A validated atomic response, reconciled total or exhausted provider cursor can prove completion under the relevant contract. HTTP success, a short page, an empty DOM and reaching a page, job, action, byte or time limit cannot. Repeated cursors, conflicting duplicates, unapproved redirects and unexplained gaps invalidate completeness.

| Provider | Distinctive check |
|---|---|
| Workday | Bind tenant, site, host and apply host. At 2,000 jobs or more, partition by advertised facets, reconcile every leaf, recheck the root and require an exact unique-ID union. Unsplittable capped leaves fail closed. |
| SmartRecruiters | Check raw page size before retaining jobs. Reconcile non-overlapping publication IDs against a stable `totalFound`. |
| Dayforce and SAP SuccessFactors | Bind the Candidate Portal route and same-session CSRF state for Dayforce. Resolve columnized SAP results by unique headers and verify requisition and apply identity. |
| Rendered HTML and XML | Check final navigation identity before parsing rendered pages. For feeds verified against a listing count, require stable counts before and after enumeration. |

When a provider permits a mutation retry, Ping discards the first traversal and restarts once with the remaining budget. It never combines two snapshots. [HTTP handling](internal/ping/http.go) applies provider-specific pacing, bounded retries and rate-limit holds. Comparable transient failures trigger cooldowns of 6, 12 and then 24 hours starting at the third failure. Workday listing throttles can impose an earlier hold. Identity and schema errors need investigation.

### Joining observations across scopes

Go evaluates profile regular expressions with RE2 and passes match evidence to JavaScript. Eligibility filters, preferences and ranking operate on candidates independently of inventory reconciliation. A change in search preferences cannot remove a job from an employer's inventory.

For a durable dashboard update, Go seals and reads back the inputs before staging. Each synchronization session binds one scope and configuration fingerprint. Chunks are limited to **200 rows and 524,288 serialized bytes**. PostgreSQL finalizes each scope transactionally, reconciles its ownership, derives canonical activity across owners and records an idempotent receipt. A job stays active while another scope still owns it.

### Protecting the dashboard

JavaScript projects `New Jobs`, `Active Jobs`, `Companies`, `System Status` and six industry views. The [Sheets worker](internal/review/sheets.mjs) checks protections. Go holds the credentials, binds sheet IDs to approved names and validates ranges, operations and field masks. Values use RAW writes. The personal `Applications` tab stays outside the managed set. Publication status advances only after formatting succeeds. Multiple Sheets calls can leave a partial update.

## Correctness and Validation

**Two complete absences** in the owning scope are required by default to close an ordinary missing posting. Failed, incomplete, capped, discovery-only, manual, unsupported and cooldown-skipped runs have no absence authority. Cross-source equivalence requires exact identity. Similar titles and locations cannot merge histories. Removing a registry row never retires a scope.

- [Provider replay](internal/ping/providers_test.go) uses recorded responses and synthetic transports. Golden cases include positive, empty, malformed and rejected inventories. Intercepted Chromium routes exercise real browser behavior offline.
- [Review regression tests](internal/review/golden.test.mjs) compare decisions against recorded examples. The corpus also covers health keys, job identities, ranking, lifecycle transitions, persistence payloads and worksheet projections.
- [Dashboard integration tests](internal/ping/pipeline_test.go) exercise commit, blocked publication, lease release and resume with simulated services. Offline examples sample behavior and cannot establish complete production parity.

[Offline CI](.github/workflows/offline.yml) installs pinned dependencies, then runs the verifier without service credentials. The Linux launcher blocks non-Unix sockets and io_uring during checks. The verifier checks module consistency, formatting, vet, builds, tracked credential patterns, registry validation, dashboard dry-run, JavaScript syntax, uncached Go race tests and Node tests. It rejects incomplete result streams. Logs go to `build/go-test.jsonl` and `build/node-test.tap`.

### Changing a source

Verify first-party identity, scope, stable IDs, mutation handling, terminal evidence and full inventory accounting. Preserve the exact prior registry and overlay rows in a rollback record. Deterministic fixtures alone cannot activate a source. A separately authorized, bounded, non-persistent canary must generally return `PASS_COMPLETE`. Retain its evidence and review any scope or ownership change separately.

Restore only the affected rows after checking applicability against the current configuration. Never overwrite unrelated changes with a historical snapshot. Rollback preserves lifecycle history and forward migrations. Historical evidence in [config/rollback](config/rollback) includes original paths and compressed records containing prior rows. Use Git history for their matching revisions.

## Repository Layout

| Directory | Responsibility |
|---|---|
| [cmd/](cmd) | [Ping CLI](cmd/ping) and [tools](cmd/tools) for offline isolation, verification, credential checks and CI reporting |
| [internal/](internal) | [Go pipeline](internal/ping), [browser automation](internal/browser), [JavaScript review](internal/review), adjacent tests and [shared fixtures](internal/testdata) |
| [config/](config) | Registry, reviewed repairs, parent mappings, industry and historical coverage inputs, candidate profile, freshness policy and isolated rollback records |
| [sql/](sql) | Supabase schema, ordered migrations, administrative checks and recovery SQL |

## Setup

Use Go 1.27.5, Node.js 22.23.4, npm and Git. Run from the checkout root with Node on PATH. The executable loads configuration and worker modules from the checkout, including for offline profile validation.

```sh
go mod download
go mod tidy -diff
npm ci --ignore-scripts --no-audit --no-fund
go build -o build/ping ./cmd/ping
build/ping validate
```

For browser collection or the complete test suite, install matching Chromium and its system libraries. Full verification requires Linux amd64 or arm64 with seccomp and a C compiler for Go race detection. Dependency installation needs network access. The checks that follow run offline.

```sh
./node_modules/.bin/playwright install --with-deps chromium
node cmd/tools/verify.mjs
```

For focused checks after building the launcher, run

```sh
build/offline go test -race ./internal/ping -run '^TestDashboardTransaction$'
build/offline node --test internal/browser/worker.test.mjs
```

### Configuration

The loader reads [target_companies.yaml](config/target_companies.yaml) and applies [reviewed replacements](config/company_careers_reliability_repairs_v1.yaml) where enabled. [Parent mappings](config/company_parent_source_mappings.yaml) affect reporting. The [original inventory](config/company_remaining_inventory_v2.csv) supplies the coverage comparison. Rollback files and fixtures are outside dispatch.

Use [candidate_profile.yaml](config/candidate_profile.yaml) and [freshness.yaml](config/freshness.yaml) or pass `--candidate-profile` and `--freshness-config`. Supply a timezone offset with `--as-of`. Student and dashboard searches default to Canada, the United States and Remote.

Offline checks need no credentials. For authorized integrations, export the relevant settings from [.env.example](.env.example). Only the LinkedIn worker reads an optional local `.env`. It supports cookies, a Chromium profile or username and password. Authentication challenges stop collection. Keep `SUPABASE_SERVICE_ROLE_KEY` private and use the HTTPS project root for `SUPABASE_URL`. Share the destination identified by `GOOGLE_SHEET_ID` with the service account and point `GOOGLE_CREDENTIALS_PATH` to its private JSON file.

<details>
<summary>Database installation order for administrators</summary>

Database changes require separate approval and a backup. For a clean database start with [the base schema](sql/supabase_schema.sql). For upgrades verify the installed revision first. Apply outstanding [migrations](sql/migrations) in this order, including the same-day dependencies.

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

</details>

## Running Ping

Start with these read-only commands. Dry runs print the execution plan without contacting providers or writing results.

```sh
build/ping validate
build/ping search "Software Engineer" --scrapers company_careers --dry-run
build/ping linkedin "Software Engineer" "Canada" --dry-run
build/ping student --dry-run
build/ping dashboard --dry-run
```

Use `build/ping COMMAND --help` for flags. Search defaults to LinkedIn, Remote, full-time, mid-level and three jobs. Select both channels with `--scrapers linkedin company_careers`. The limit is shared across scrapers with a minimum of one each.

### Command effects

External operations require separate authorization. In particular, `dashboard --audit` contacts employers.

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

Exit codes are 0 for success, 1 for operational failure and 2 for usage errors. A successful process can include individual source failures. Compare `company_careers_ranked_*` with `company_careers_coverage_*`, `company_careers_failures_*` and student diagnostics in the output directory. Search and student commands use `jobs/jobsearch.db`.

### Dashboard operations

[Production scraping](.github/workflows/hourly-job-radar.yml) is **manual only**. Scheduled scraping is disabled. The workflow uses durable synchronization, keeps raw logs private and publishes a sanitized summary. Check acquisition receipts for a complete roster, contiguous sequence, matching configuration and one terminal event per slot. Missing observations remain unknown. Keep adaptive Workday scheduling disabled pending a reviewed profile.

A pending journal blocks fresh durable collection. Check the original run and writer lease before recovery. An `uploading` journal has no sealed inputs and needs manual review. For a sealed `pending` journal, drain other writers and use the original revision, settings and destination with `resume_scan_id`. Resume requires a free or expired 75-minute lease and inputs younger than four days. It skips committed receipts and retries publication without reacquiring jobs. Stop on missing chunks, checksum failures or conflicting receipts. Inspect any partial worksheet changes before retrying.

Retention is plan-only through the CLI. Keep application-linked records and pending recovery history protected. The default policy uses 60 days for job age and seven days for sync history. Retention execution and scope retirement are separate administrative decisions.

## What I Learned

- **Model what a scan proved.** A request count helped me explain provider cost, but it could never tell me whether a missing posting was gone. Keeping dispatch, inventory and absence decisions separate made failures easier to diagnose.
- **Use recorded decisions to migrate behavior.** Replaying the same registry rows, scores and lifecycle cases let me move responsibilities between Python, Go and JavaScript while checking the results users depend on.
- **Test the interval between writes.** A database commit can succeed just before a protected sheet blocks publication. That failure case shaped the receipt and resume design.

## Future Work

- Extend replay coverage for provider changes that occur between pagination requests, especially overlapping facets and shifting totals.
- Measure whole-pipeline latency on reproducible offline workloads, separating queue time, parsing, browser startup and review.
- Explore incremental collection for providers with reliable change tokens and a verifiable fallback to full inventory scans.

## License and Attribution

Ping descends from [JobSearch-Agent](https://github.com/sreekar2858/JobSearch-Agent) by `sreekar2858` through RoleRadar and retains the inherited [GNU GPL v3.0](LICENSE) (`GPL-3.0-only`). The package name `role-radar` and workflow identifiers containing `job-radar` remain for compatibility.

The [SmartRecruiters adapter](internal/ping/boards.go) draws on the [Jobseek monitor](https://github.com/colophon-group/jobseek/tree/ac3a4e434183fd7bdac6d6b83912371388521e4b/apps/crawler/go/smartrecruiters-monitor) by Viktor Shcherbakov, including inventory and detail handling. Its upstream MIT notice follows.

<details>
<summary>Jobseek MIT license</summary>

MIT License

Copyright (c) 2025 Viktor Shcherbakov

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

</details>
