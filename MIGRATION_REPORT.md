# Ping migration report

**New roles. Less noise.** The production registry still has 533 sources.
The Go and Node checkout builds and passes the public offline suite. The
baseline is the local annotated tag `python-final` at `ecfe371`. This report
covers local work on `migration/go-js`. Production systems were untouched.

This is the original migration record. The [current architecture](docs/ARCHITECTURE.md)
and [offline checks](docs/OPERATIONS.md#offline-validation) reflect the subsequent
Go and JavaScript rebalance.

## 1. Runtime architecture

[Architecture](docs/ARCHITECTURE.md) maps the implementation files.
`cmd/ping` runs one Go pipeline. Go loads the registry, validates identities,
schedules HTTP work, applies request budgets and cooldowns, extracts and
normalizes jobs, checks terminal evidence and reconciles lifecycle. It also
ranks jobs, writes local files and SQLite, synchronizes Supabase and publishes
Sheets. No application server is needed.

Node.js ES modules own Playwright sessions, rendered navigation and LinkedIn
authentication. Go invokes one serialized worker per browser path and verifies
its frames. [Protocol version 1](docs/BROWSER_PROTOCOL.md) defines JSONL
requests, dispatch ordinals, errors, limits, cancellation and exit codes.
Only protocol frames go to stdout. The employer worker receives no integration
credentials. A page or request limit cannot authorize absence.

## 2. Implementation and safeguards

- Kept the single production input, reviewed repair overlay, student policy,
  profile, stable scope and health keys, output columns and database objects.
- Separated inventory from hydration. A failed, partial, discovery-only,
  capped, unsupported, manual or deferred result has no absence authority.
  Verified unreadable identities protect prior rows. An ordinary removal
  needs two complete absences within the owning scope. Equivalence is exact.
- Preserved per-source containment, registry ordering, bounded retries, provider
  holds, single-restart mutation handling, Workday recovery admission and
  independent dispatch accounting. A later stage can fail after acquisition.
- Implemented scoped staging, bounded chunks, idempotent receipts, abort,
  keyset reads, health persistence, private snapshot read-back, leases and
  resume. Application retention only requests the guarded plan. The retirement
  RPC client requires explicit evidence and has no collection call site.
- Kept the ten managed tabs and excluded Applications. Service-account OAuth,
  protected-tab preflight, RAW writes, formatting and final publication status
  are separate operations. A health write failure after a non-durable commit
  now preserves the committed scan counters.
- Migrated the scheduled workflow, secret checks and public log boundary.
  Preserved the schedule, concurrency group, job, manual resume input,
  checkout/cache/upload SHAs, artifact name and 30-day retention. Replaced the
  interpreter setup action with SHA-pinned Go and Node actions. Added an
  offline test workflow without integration secrets.

## 3. Repository structure

| Baseline, 432 tracked files | Final, 298 tracked files |
|---|---|
| `main.py`, `src/` and 31 operator scripts | `cmd/ping`, `internal/ping`, `browser/` and three Go support commands |
| 140 interpreter test files and helpers | 26 Go test files, two Node test modules, 25 JSONL datasets |
| Interpreter version, package metadata and two dependency exports | `go.mod`, `go.sum`, `.nvmrc`, `package.json` and `package-lock.json` |
| One scheduled workflow | Migrated schedule plus offline CI and `scripts/verify.sh` |
| 45 config files, 57 historical records, 20 SQL files under sql/ and eight non-code test assets | Same files, including the separate SQL test and private evidence manifest |
| Four documents under docs/ | Five, including the browser protocol, plus the checklist, removal ledger and this report |

## 4. Code-only size

cloc 1.98 counted tracked application, test, tool and SQL files. Excludes
comments, blank lines, generated outputs, dependencies, data, manifests,
documentation and workflow YAML. The SQL test is included in both columns.

| Language | Baseline lines | Share | Final lines | Share |
|---|---:|---:|---:|---:|
| Python | 101,804 | 94.31% | 0 | 0% |
| Go | 0 | 0% | 21,408 | 76.01% |
| JavaScript | 0 | 0% | 596 | 2.12% |
| Shell | 0 | 0% | 22 | 0.08% |
| SQL | 6,138 | 5.69% | 6,138 | 21.79% |
| **Total** | **107,942** | **100%** | **28,164** | **100%** |

The 73.91% reduction includes retirement of historical validators and
consolidation of tests. At each revision, list tracked files with
`git ls-files`, select extensions `py,sql` or `go,mjs,sh,sql`, and pass
that list to `cloc --list-file=FILES --csv --quiet`. For the new tree add
`--force-lang=JavaScript,mjs`. No TypeScript application code was introduced.

## 5. Dependencies

| Set | Direct | Transitive | Measurement |
|---|---:|---:|---|
| Tagged runtime export | 9 | 42 | 51 pinned distributions. The broader development lock has 57 entries including the project |
| Go commands | 7 | 2 | Nine nonstandard modules in `go list -deps ./cmd/...` |
| Node on Linux | 1 | 1 | Playwright 1.57.0 and playwright-core 1.57.0. The npm lock also includes optional Darwin fsevents 2.3.2 |

The full Go module build list has 25 external modules, including 18 indirect
ones. Its additional modules include dependencies unused by these executables.
`go.sum` also pins the yaml.v3 test dependency. Go 1.27.5 and Node 22.23.4
were used. [Decision log](MIGRATION.md) explains CSS selectors, Unicode,
SQLite, OAuth and the Linux socket filter. The other direct modules provide
YAML and HTML parsing. Standard library XML suffices. External lint and
measurement tools remain outside the application dependency graph.

## 6. Verification and parity evidence

The pre-removal public run passed **3,429 tests and 842 subtests** in 133.50 s
on CPython 3.11.17 and pytest 9.1.1 with plugin autoload disabled. Eleven
private cases were deselected. A successful instrumented public run produced
reusable mock inputs. An additional recorder incorrectly wrapped a static
method and caused 53 instrumentation failures. Affected outputs were excluded.
No new baseline run or golden regeneration was used for final validation.

A local clone of `3fea333` installed the locked packages, then passed the
complete verification script at `3fea333:scripts/verify.sh` on its first run.
Installation and metadata lookup were separate from testing. The final
setup-only adjustment in `22c026c` was checked with a new module cache,
file-backed dependency proxy, disconnected tidy, module verification and
actionlint. No application or test changes followed the full suite.

| Check | Result |
|---|---|
| Go tests with `-race -count=1` | 69 top-level tests and 241 subtests passed. No failed or skipped test. cmd/ping has no package-local tests and its executable ran validate and dry-run |
| Node `node:test` | 7 passed, 0 failed, 0 skipped, 2.64 s. Includes real headless Chromium with intercepted routes |
| Build and static checks | Go builds, gofmt, vet, module checks, staticcheck 2026.2.2, Node syntax, ESLint 9.39.2, Prettier 3.7.4, actionlint 1.7.12 and tracked credential scan passed |
| Network boundary | Seccomp permits Unix sockets and blocks IPv4, IPv6 and io_uring. HTTP services use in-memory handlers. Chromium ran with the filter outside the workspace IPC restriction |
| Data integrity | Baseline diff empty for config, SQL, reports, test fixtures, SQL test and private manifest. Profile moves are byte-identical |

[Golden data](internal/ping/testdata) contains 2,923 records in 25 files.
These are observations and examples, not a count of independently executed
tests. The suite compares the following contracts.

- 533 registry rows in original and repaired student modes, nine job identity
  examples, six HTML conversions and 95 finalizer decisions.
- 223 provider examples with 139 positive, 26 empty, 55 invalid and three
  rejected after extraction. Positive tests check request routes, recorded
  jobs and authority. The corpus supplies 145 health labels and 49 nonempty
  inventory expectations. Negative tests require fail-closed results.
- One profile, 330 education decisions, 225 location cases, 292 exclusions,
  60 preferences, 164 student scores, 267 general scores and 36 ranked lists.
- 139 lifecycle reconciliations, 98 dates, 98 posting annotations, 97 trusted
  dates, 95 unverified-date decisions and 54 retention ages.
- 40 stored payloads, seven chunk examples, 44 job rows, three company rows,
  six status examples and one 154-operation formatting batch.

The end-to-end HTTP double exercised two observations and one ranked job,
a committed synchronization, a blocked managed tab, lease release and
successful resume. Across both attempts it observed one acquisition, one
finalization and one successful publication. Other tests cover changed scope,
corrupt journals, live leases, ambiguous responses, duplicate receipts,
provider holds, mutation, budgets, cancellation, isolation and partial results.

## 7. Source reconciliation

`build/ping validate` reported zero network requests, **533 companies, 533
sources and 533 scopes**. There are 532 active rows across 41 platform keys,
including 27 discovery-only sources. The other row stays in manual review.
Five parent mappings add no source. All 43 dispatch families have a positive
fixture. HawkSearch and source XML are retained without active rows.
The table counts effective active targets and recorded provider cases.

| Family | Active | Replays | Positive | Family | Active | Replays | Positive |
|---|---:|---:|---:|---|---:|---:|---:|
| adp | 8 | 4 | 2 | javascript_embedded_data | 10 | 10 | 8 |
| amazon | 1 | 1 | 1 | jobvite | 2 | 3 | 1 |
| apple | 1 | 3 | 1 | lever | 25 | 5 | 3 |
| ashby | 72 | 5 | 3 | mcloud_cws | 1 | 2 | 1 |
| atlassian | 1 | 1 | 1 | meta | 1 | 3 | 1 |
| avature | 7 | 3 | 2 | oracle_recruiting | 16 | 2 | 1 |
| bamboohr | 7 | 2 | 1 | paycor | 2 | 3 | 1 |
| beesite | 2 | 1 | 1 | peoplesoft | 1 | 3 | 1 |
| browser_rendered_html | 4 | 1 | 1 | phenom | 16 | 4 | 2 |
| clearcompany | 1 | 2 | 1 | public_json | 7 | 9 | 8 |
| cornerstone_csod | 1 | 1 | 1 | sap_successfactors | 44 | 34 | 29 |
| dayforce | 5 | 3 | 1 | shopify | 1 | 3 | 2 |
| deel | 1 | 2 | 1 | smartrecruiters | 17 | 3 | 1 |
| eightfold | 12 | 3 | 1 | source_xml | 0 | 3 | 1 |
| exalead | 1 | 1 | 1 | startdate | 1 | 2 | 1 |
| first_party_json | 1 | 3 | 1 | static_html | 24 | 70 | 41 |
| google | 1 | 2 | 1 | talentbrew | 4 | 1 | 1 |
| greenhouse | 102 | 6 | 4 | teamtailor | 1 | 1 | 1 |
| hawksearch_v2 | 0 | 2 | 1 | uber | 1 | 1 | 1 |
| hibob | 3 | 2 | 1 | ukg_pro | 5 | 2 | 1 |
| ibm_search | 2 | 2 | 1 | workday | 108 | 4 | 2 |
| icims | 12 | 5 | 3 |  |  |  |  |

The corpus includes both ADP variants, three iCIMS routes, eight public JSON
and eight embedded-data variants. All 44 SAP profiles resolve to 22 baseline,
nine reviewed first-stage and 13 reviewed second-stage contracts. Workday
tests cover a 2,000-job facet traversal and root revalidation. The additional
PCSx tests check the original terminal fixture, retries, shared budget,
replacement and repeated drift. A passing fixture establishes no live health.

## 8. Offline benchmarks

Both measurements used Linux amd64 on the same Ryzen 7 7800X3D, CPU 2,
one warm-up, nine sequential single-operation samples and no Internet
sockets. Go used GOMAXPROCS=1. Times are median milliseconds per workload.
They exclude build time. The samples were taken at different times.

| Workload | CPython | Go | Baseline / Go |
|---|---:|---:|---:|
| Load repaired registry, apply student settings and derive all health keys | 298.74 | 79.982 | 3.74× |
| 10,000 HTML-to-text conversions | 26.97 | 12.364 | 2.18× |
| 10,000 authoritative-total metadata decisions | 70.37 | 4.224 | 16.66× |

The last row compares Python metadata normalization with the Go evidence check
and result construction. It excludes full job accounting and database
finalization. These microbenchmarks cannot predict entire scan timing.

```sh
GOMAXPROCS=1 build/offline taskset -c 2 go test ./internal/ping \
  -run '^$' -bench=. -benchtime=1x -count=10
```

For the tagged comparison use an isolated `python-final` checkout and the
same socket filter and CPU binding. Warm each callable once then take the
median of `timeit.repeat(fn, number=1, repeat=9)`. The historical callables
materialize lists of the following values under `src.scraper.company_careers`.

1. `source_cooldown.source_health_key` for each
   `student_roles.configure_student_targets(registry.load_target_companies(apply_reliability_repairs=True))` row.
2. `adapters.html_to_text("<p>R&amp;D   Intern</p><br>Calgary")` 10,000 times.
3. `source_health.finalize_source_scan` with 20 collected jobs, each time using
   fresh `models.SourceScanMetadata` with scan complete, validated source,
   authoritative total present, total 20, evidence `authoritative_total` and
   stop `reported_total_reached`.

The Node collector measured **71.399 ms** per fresh context render and
release in a warm Chromium process, using the same CPU, isolation and
sampling rule. The route fulfilled `https://example.test/jobs` in memory
with `<html><a class="job">Intern</a></html>`. Use the worker test request
with selector `a.job`, no scroll and a 3,000 ms timeout. Each measured pair
required one dispatch and the expected DOM. No paired Python browser timing
was captured, so no browser speedup is claimed.

## 9. Cleanup

[DELETIONS.csv](DELETIONS.csv) matches the complete `git diff --no-renames
--diff-filter=D --name-only python-final` set. Of the 287 baseline paths,
281 were interpreter files (one root entry, 109 under src, 31 scripts and
140 tests or helpers), four were packaging and dependency files, and two
SAP profiles moved intact. Removed local bytecode and test caches. Superseded
investigation, rollout, candidate validation and redaction scripts remain
recoverable at the tag. Kept the registry, historical rollback documents,
source contracts, public fixtures, SQL and attribution.

## 10. Limits of the evidence

- The [private evidence manifest](tests/private_evidence_manifest.json)
  lists eight unavailable inputs for 11 tagged cases. They include dated
  coverage, failures, student diagnostics, run history, Pareto analysis and
  two Micron identity files. No substitutes were generated.
- The new behavioral suite samples provider paths. It does not establish
  every legacy assertion, every edge combination or the live state of any
  employer. Mock URLs and simulated transport failures are documented in
  [MIGRATION.md](MIGRATION.md). Authenticated LinkedIn recordings were
  unavailable. Its browser tests use synthetic pages.
- No live provider, external service, SQL engine migration, retention
  execution, GitHub runner or deployment was tested. Existing journals must
  resume on their original revision. No adaptive profile or post-pause
  Workday board is approved. Incremental collection remains disabled.
- Public CI uses a smaller validated summary. The Go failure receipt leaves
  unavailable structure and mutation details null. Historical analyst and
  one-off canary commands were retired. Their output is outside the tested
  production pipeline. Browser authentication uses isolated sessions and
  resource restrictions without legacy fingerprint changes.

## 11. Interpreter elimination

```sh
git ls-files | grep -E '\.py$|(^|/)requirements[^/]*\.txt$|pyproject\.toml|uv\.lock|\.python-version|Pipfile'
```

Standard output was empty. grep exited 1, indicating zero matches.
Workflows, build scripts, dependency metadata and current setup have no
interpreter requirement. Legacy filenames remain as provenance in examples,
the private manifest, a history scanner fixture exception and the ledger.

## 12. Local history and status

`python-final` points at `ecfe3711fafe4ff3c39dfa25612ebfabfea53b29`. It
captures incoming implementation changes on top of detached `bfaa053`.
The following local commits precede the report commit.

- 3b13b81 Record Python baseline, proposed removals and pin Go and Node toolchains
- 82b7252 Port effective source registry, stable identities and central inventory authority with Python goldens
- 7f5081d Implement bounded HTTP transport, Workday partitions, cooldowns and four board APIs
- 92d1458 Port counted ATS collections and identity-checked ADP and Dayforce hydration
- 4d1c09b Port employer search, Shopify hydration and bounded public feed collection
- 7870149 Preserve public and embedded JSON variants, HTML identity and linked detail inventory
- dd7d87a Validate pagination, identity and listing scope for Phenom, Avature, iCIMS and TalentBrew
- 982c520 Bind SuccessFactors table, tile and columnized collection to reviewed identities
- 2ce7416 Resolve static listing records, structured postings and counted employer pagination
- 4b868cb Drive isolated Playwright contexts through a bounded cancellable JSONL subprocess
- 6f415c7 Unify student selection, education, candidate preferences and freshness-aware ranking
- 8490d5b Reconcile exact scope ownership, protected inventory, reposts and two-scan absences
- 84c748b Schedule bounded collectors, isolate source failures and preserve public acquisition receipts
- ec685fd Stage scope-local Supabase observations and recover sealed dashboard transactions
- 04c7a3e Publish protected dashboard tabs with service account OAuth and replay formatting contracts
- a2fb6e7 Preserve SQLite jobs and coverage, ranking and student diagnostic artifacts
- e1eb35d Connect CLI, desktop and LinkedIn search, dashboard recovery and protected publication
- 320de71 Migrate scheduled CI and isolate browser tests, credential checks and public diagnostics
- f32209e Restore Eightfold traversal receipts and enforce preflight and post-commit safeguards
- 669c118 Reconcile every baseline removal with its replacement or historical record
- a41b77c Retire the tagged Python tree, old environment and superseded operator scripts
- 3fea333 Document Go and Node operation, evidence boundaries and recovery after cutover
- 22c026c Prepare the exact build and verification dependency sets before network isolation

The branch is `migration/go-js`. The only pre-existing untracked entry is
`audit/`. It was left outside Git. The verification clone had no working
tree changes. Use `git log --reverse --oneline python-final..HEAD` to include
the report commit.

## 13. Production boundary

All changes are local. No live collection, recovery probe, canary,
production workflow, Supabase or Sheets access, SQL execution, deployment,
remote write, push, merge or source activation occurred. Dependency setup
and action pin checks were separate from offline validation.
