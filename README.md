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

Python 3.11 is the repository baseline.

```powershell
git clone https://github.com/Mahmood-Elahi/Ping.git
Set-Location Ping
python -m venv .venv
.\.venv\Scripts\Activate.ps1
python -m pip install uv
uv sync --locked --dev
python -m playwright install chromium
Copy-Item .env.example .env
```

On macOS or Linux, activate with `source .venv/bin/activate` and copy the
environment template with `cp .env.example .env`.

`pyproject.toml` is the dependency declaration and `uv.lock` is the
cross-platform lock. `requirements.txt` is a generated, pinned runtime export
used by the scheduled GitHub Actions workflow. See [Operations](docs/OPERATIONS.md)
for the export command. Run `python -m pytest -q` for offline verification.

Run a direct company-careers search:

```powershell
.\.venv\Scripts\python.exe main.py search "Software Engineer" `
  --locations "Canada" "Remote" `
  --scrapers company_careers `
  --max-jobs 5
```

Run both acquisition paths:

```powershell
.\.venv\Scripts\python.exe main.py search "Software Engineer" `
  --locations "Canada" "Remote" `
  --scrapers linkedin company_careers `
  --max-jobs 5
```

These search commands contact external sites. For a no-network dashboard
preflight, use:

```powershell
.\.venv\Scripts\python.exe scripts\update_student_dashboard.py --dry-run
```

## Configuration and credentials

Copy `.env.example` to `.env` and set only the integrations you use. Important
groups are:

- LinkedIn: `LINKEDIN_USERNAME`, `LINKEDIN_PASSWORD`, or the documented cookie
  and profile alternatives.
- Supabase: `SUPABASE_URL`, `SUPABASE_SERVICE_ROLE_KEY`.
- Google Sheets: `GOOGLE_SHEET_ID`, `GOOGLE_CREDENTIALS_PATH`.

Never commit credentials. The Supabase service-role key is backend-only.

The active direct-source registry is `config/target_companies.yaml`. Candidate,
canary, rollback, and historical validation registries are intentionally
separate and are not normal production inputs. Student relevance, industry,
freshness, and retention settings live under `config/` as named in
[Operations](docs/OPERATIONS.md).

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
listed in [Architecture](docs/ARCHITECTURE.md). Verify with `--dry-run` before
any external operation. Normal updates can mutate Supabase and Sheets; see the
operations safety table before running them.

## Authoritative documentation

- [Architecture](docs/ARCHITECTURE.md) — data flow, components, persistence,
  lifecycle, and incremental-crawl design.
- [Source Contracts](docs/SOURCE_CONTRACTS.md) — mandatory identity, scope,
  completeness, activation, rollback, and retirement rules.
- [Operations](docs/OPERATIONS.md) — setup, configuration, commands, outputs,
  dashboard operation, and deterministic verification.

Codex sessions must also follow [AGENTS.md](AGENTS.md).

## Attribution

Ping began as an extension of the open-source
[JobSearch-Agent](https://github.com/sreekar2858/JobSearch-Agent) project by
`sreekar2858`, through the upstream RoleRadar project. This repository retains
that attribution and the inherited GNU General Public License v3.0 in
[LICENSE](LICENSE); package metadata identifies it as `GPL-3.0-only`. No
third-party material is relicensed by this statement.

See the [Jobseek adaptation notice](docs/JOBSEEK_ATS_ADAPTATION.md) for the SmartRecruiters attribution and MIT license.
