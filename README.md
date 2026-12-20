# Ping

[![Go](https://img.shields.io/badge/Go-1.27.5-007D9C?logo=go&logoColor=white)](go.mod)
[![JavaScript](https://img.shields.io/badge/JavaScript-ES2024-F7DF1E?logo=javascript&logoColor=black)](package.json)
[![SQL](https://img.shields.io/badge/SQL-PostgreSQL-4169E1?logo=postgresql&logoColor=white)](sql/)
[![Playwright](https://img.shields.io/badge/Playwright-1.57.0-2EAD33)](package.json)

Ping is a concurrent, global job intelligence platform that combines Go, JavaScript, browser automation, and transactional database management to collect, normalize, rank, and track tens of thousands of job postings across hundreds of employer career portals. While Ping supports job discovery worldwide, my goal is to make opportunities more accessible to Canadian students, support our local Calgary community, and help fellow job seekers navigate an increasingly competitive job market.


I built Ping after noticing that many job discovery platforms prioritize the US market while overlooking opportunities in Canada, especially in Calgary and Alberta. As a Canadian engineering student, I wanted to give back to our student community by building something that makes finding internships and career opportunities a little easier for all of us.



**290+ employer sources successfully scanned · 89,000+ postings
processed in a single run · 43 supported adapter families**

[Architecture](#architecture) ·
[Metrics](#metrics) ·
[Technical Highlights](#technical-highlights) ·
[Why These Technologies](#why-these-technologies) ·
[Setup](#setup-and-build) ·
[Running Ping](#running-ping) ·
[What I Learned](#what-i-learned) ·
[Future Work](#future-work)

## Core Features

- Concurrent acquisition across hundreds of global employer career
  portals using bounded Go workers, provider-specific request budgets,
  and adaptive rate-limit handling.
- Unified adapter architecture supporting recruitment platforms
  including Workday, Greenhouse, Lever, Ashby, SmartRecruiters,
  and SAP SuccessFactors.
- Playwright-based browser automation for dynamic career portals
  and JavaScript-rendered content.
- Personalized opportunity ranking based on candidate preferences,
  technical relevance, education, geography, eligibility, and freshness.
- Completeness-gated job lifecycle management that prevents
  temporary acquisition failures from incorrectly removing jobs.
- Automated reporting through JSON, CSV, SQLite, Supabase,
  and Google Sheets.

## Architecture

```text
            Source Registry & Candidate Profile
                           |
                           v
                Go Concurrent Orchestrator
                           |
              +------------+------------+
              |                         |
              v                         v
       HTTP / ATS Adapters      JavaScript / Playwright
              |                  Browser Automation
              |                         |
              +------------+------------+
                           |
                           v
              Normalization & Validation
                           |
                           v
              Inventory Completeness Check
                           |
              +------------+------------+
              |                         |
              v                         v
      Lifecycle Management       Coverage & Source Health
              |
              +-------------------------+
              |                         |
              v                         v
     JavaScript Review Engine     Database Synchronization
       |-- Eligibility                  |
       |-- Candidate scoring            v
       |-- Freshness             PostgreSQL / Supabase
       `-- Ranking                      |
              |                         v
              v                  Dashboard Projection
      Ranked Opportunities              |
              |                         v
              v                    Google Sheets
       JSON / CSV / SQLite
```

The Go orchestration layer coordinates concurrent HTTP acquisition,
source isolation, request scheduling, normalization, and lifecycle
management.

JavaScript workers provide specialized browser automation,
eligibility evaluation, ranking, and reporting. Communication
between Go and JavaScript uses a structured JSONL protocol with
validated responses, bounded request sizes, deadlines, and
controlled process lifecycles.

PostgreSQL maintains persistent job identities, source ownership,
observation history, and transactional lifecycle state.

## Metrics

### Production Results

The following results were recorded during a historical
end-to-end production scan.

| Metric | Result |
|---|---:|
| Configured employer sources | 533 |
| Authoritatively completed sources | 293 |
| Job postings collected | 89,585 |
| Job postings normalized | 89,585 |
| Opportunities retained after filtering | 3,060 |
| Final ranked opportunities | 1,483 |
| Total execution time | 25 min 10 sec |
| Average processing throughput | 59.3 postings/sec |

Ping processed approximately 90,000 job postings in a single
execution, transforming a large collection of heterogeneous
recruitment data into a personalized, ranked opportunity list.

### Engineering Metrics

| Metric | Result |
|---|---:|
| Supported adapter families | 43 |
| Active platform integrations | 41 |
| Configured active sources | 532 |
| Golden regression records | 2,923 |
| Go tests and subtests | 318 |
| JavaScript tests | 136 |
| Total passing tests and subtests | 454 |

Production results reflect a historical live scan. Engineering
metrics reflect the current implementation and offline validation.
Live acquisition completeness depends on provider availability,
rate limits, and external platform behavior.

## Technical Highlights

### Concurrent Acquisition

Independent employer inventories are collected through a bounded
worker pool, allowing multiple network-bound acquisition tasks
to execute concurrently.

Provider-specific throttling, retry policies, request budgets,
and cooldowns prevent individual failures or rate limits from
blocking the broader acquisition pipeline.

Browser-based collection operates through an isolated
Playwright worker, keeping browser execution separate from
the main HTTP acquisition engine.

### Inventory Completeness and Lifecycle Safety

An empty shortlist can mean that no roles matched, that an
employer has no openings, or that a request failed halfway
through pagination.

Ping distinguishes between these outcomes by tracking
source identity, stable posting IDs, inventory counts,
pagination state, and terminal evidence.

| Acquisition outcome | Lifecycle decision |
|---|---|
| Complete and authoritative | May advance removal decisions |
| Partial inventory | Preserve existing job state |
| Failed acquisition | Preserve existing job state |
| Unverified source identity | Reject removal authority |

A successful HTTP response alone is not sufficient to establish
inventory completeness. This fail-closed approach separates
successful execution from verified acquisition.

### Provider-Specific Integration

Recruitment platforms expose different data structures,
pagination mechanisms, authentication requirements, and
inventory contracts.

| Platform | Acquisition strategy |
|---|---|
| Workday | Facet partitioning, tenant validation, inventory reconciliation |
| SmartRecruiters | Stable inventory totals and unique publication identities |
| Greenhouse / Lever | Structured API acquisition and posting normalization |
| Rendered career portals | Browser automation and navigation identity validation |

Each adapter translates provider-specific behavior into
a consistent acquisition and validation model.

### Personalized Ranking

Ranking operates independently from inventory reconciliation,
ensuring changes in candidate preferences cannot incorrectly
alter employer job inventories.

The ranking pipeline evaluates:

- Education and employment eligibility
- Technical domain and role relevance
- Geographic and employment preferences
- Candidate-specific scoring
- Posting freshness and urgency

The resulting opportunity list is deterministic, configurable,
and explainable.

### Transactional State Management

Job observations are staged and finalized through PostgreSQL
transactions. Stable job identities, source-scoped ownership,
and idempotent synchronization protect against duplicate
records and inconsistent lifecycle transitions.

A posting remains active while another valid source scope
continues to own it. Google Sheets publication is synchronized
separately from database transactions.

## Why These Technologies?

| Technology | Design rationale |
|---|---|
| Go | Lightweight concurrency, strong typing, efficient networking, and explicit resource management for large-scale data acquisition. |
| JavaScript | Flexible data transformation, browser integration, deterministic ranking, and external service integration. |
| SQL / PostgreSQL | Transactional consistency, relational constraints, persistent identities, and reliable lifecycle reconciliation. |
| Playwright | Browser-level access to dynamic content that conventional HTTP clients cannot reliably extract. |
| Supabase | PostgreSQL infrastructure with authenticated API access and server-side database operations. |
| Google Sheets | Accessible, structured presentation of ranked opportunities and acquisition health. |

The architecture separates network-intensive acquisition,
browser-dependent processing, application-level decision logic,
and persistent state management according to the strengths
of each technology.


## Repository Layout

```text
Ping/
├── cmd/
│   ├── ping/          # CLI entry point
│   └── tools/         # Verification and development tools
├── internal/
│   ├── ping/          # Acquisition and lifecycle engine
│   ├── browser/       # Playwright automation
│   ├── review/        # Ranking and reporting
│   └── testdata/      # Regression datasets and fixtures
├── config/           # Source registry and application policies
├── sql/              # Database schema and migrations
├── README.md
├── AGENTS.md
└── LICENSE
```

## Setup and Build

Requirements:

- Go 1.27.5
- Node.js 22.23.4
- npm
- Git

From the repository root:

```bash
go mod download
npm ci --ignore-scripts --no-audit --no-fund
go build -o build/ping ./cmd/ping
build/ping validate
```

Install Chromium for browser automation and browser-dependent
regression tests:

```bash
./node_modules/.bin/playwright install --with-deps chromium
```

Full offline verification requires Linux and a C compiler
for Go race detection.

## Running Ping

Validate the source registry:

```bash
build/ping validate
```

Preview the student opportunity acquisition pipeline:

```bash
build/ping student --dry-run
```

Preview a targeted job search:

```bash
build/ping search "Software Engineer" --scrapers company_careers --dry-run
```

Preview dashboard synchronization:

```bash
build/ping dashboard --dry-run
```

Run the complete offline verification suite:

```bash
node cmd/tools/verify.mjs
```

Dry runs do not contact employer providers or modify
production data. Production synchronization requires
configured database and Google Sheets credentials.

## What I Learned

- How to build concurrent backend systems in Go using goroutines,
  worker pools, HTTP clients, and provider-specific rate limiting.
- How to develop browser automation and data extraction pipelines
  using JavaScript, Node.js, Playwright, and REST APIs.
- How to design relational databases using SQL and PostgreSQL,
  including transactions, indexing, data integrity, and persistent state.
- How to integrate multiple language runtimes, design scalable system
  architectures, and ensure software reliability through automated
  testing, CI/CD, and performance profiling.

## Future Work

- Implement adaptive acquisition scheduling and incremental collection
  to improve throughput and reduce redundant network requests.
- Expand provider coverage and automate detection of external
  API and source contract changes.
- Optimize end-to-end execution through performance profiling,
  resource management, and distributed observability.
- Introduce semantic job matching alongside deterministic ranking
  to improve personalized opportunity recommendations.

## License

Released under the [GNU General Public License v3.0](LICENSE).
