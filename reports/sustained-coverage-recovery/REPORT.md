# Sustained 400+ coverage recovery

[Current recovery portfolio, bounded receipts and rollout](portfolio/README.md)

Run #440 recorded **363 of 533 authoritative COMPLETE sources**, including
352 non-Workday and 11 Workday. Another 130 were incomplete and 40 failed.
The adapter fixes, Calix candidate and disabled-by-default scheduler changes
below describe the initial offline portfolio. The linked current portfolio
supersedes the original rollout scenarios with bounded canary receipts.
[Run #440](https://github.com/Mahmood-Elahi/Ping/actions/runs/46945462076)

[Source ledger for all 533 scopes](source-ledger.csv) ·
[Runs #368–#440](run-history.csv) ·
[Workday physical telemetry review](workday-telemetry-review.json)

## Non-Workday recovery

| Source or cohort | Production evidence | Implemented change or remaining requirement |
|---|---|---|
| Twilio | 62/63 COMPLETE. #440 retained 112 normalized jobs with an inventory mismatch. The compact Greenhouse flow can produce that reason when it emits one listing job and one detail failure for the same ID. The public log omitted the detail failure type. | Allow one delayed transient GET. If a validated index row's detail returns 404/410, discard that traversal and try one independent index and detail traversal. A persistent detail rejection still blocks authority. Scanner fixtures cover both outcomes. Potential +1 after the exact failure and full inventory are verified. |
| Amazon | 62/63 COMPLETE. #440 fetched 1,956 jobs before a source-unreachable result. #439 fetched 3,029 and was COMPLETE. The public classification does not establish the failed request's HTTP status. | One delayed GET for the same term and offset after an eligible transport or 5xx error. Every term still needs exact terminal evidence. The retry honors a fixed one-extra-request source budget and leaves a provider hold or 404/410 to the existing failure path. Potential +1 if this was eligible transport or Amazon returns to normal. |
| FANUC | 56/63 COMPLETE and a mutation result in both #439 and #440. The ADP variants could keep reading after a cross-page overlap, consuming the shared budget that the replacement traversal needed. | Stop at the proven overlap. Both traversals use the original request budget and only the replacement can prove inventory. An exact-overlap fixture exercises the regression through a complete independent replacement. Potential +1 if a new traversal is stable. |
| xAI, SpaceX, Anysphere | xAI and Anysphere went from COMPLETE in #434 to zero jobs and unreachable from #435. SpaceX did the same from #436. #434 and #435 used the same revision. The #436 telemetry release did not change either listing adapter. | Verify one response at each configured listing endpoint. No source migration inferred from a redacted status. Keep all three at zero recovery credit pending first-party routing, exact scope and full inventory. |
| ExxonMobil, Ubisoft, Morgan Stanley, Uber | #440 mutation despite the PR #24 restart fix. ExxonMobil was COMPLETE on its current key in 19/21 runs, Ubisoft 61/63, Morgan Stanley 19/63 and Uber 2/63. | Existing shared restart paths remain in place. Do not layer a second collection restart on top. Capture first and replacement offsets, totals, overlap and normalized counts to distinguish unstable ordering and true upstream changes. |
| JPMorgan Chase, Oracle, Fortinet, Scotiabank | All mutated in #440 and none completed in this window. Oracle, Fortinet and Scotiabank are discovery-only. | Require a reviewed stable complete inventory or exhaustive exact partitions. Mutating offsets and discovery-only output confer no authority. |
| Deliveroo, Atlassian, Hexagon / NovAtel, SECURE, ATCO | Deliveroo has a retained 16-page candidate and exact 9-page rollback. Atlassian needs exact posting/apply identity. Hexagon and SECURE need exact indexed terminal range. ATCO's inventory mismatch persisted through #440. | Reuse the bounded board plans and resolve each exact contract before credit. Aecon and Infineon already counted as COMPLETE in #440. |

The delayed retry has a two-second delay and a maximum of one extra GET across
the source. It retries connect/read timeouts and responses 408, 425, 500,
502, 503 or 504 on the original route when no `Retry-After` is present.
Greenhouse and Amazon pass the resulting response through their normal
validation. The registry-validation wrapper keeps its existing retry
behavior. Greenhouse allows a single clean restart for a missing listed
detail, with at most two atomic index traversals and the existing 20-detail
limit per traversal. Discarded-prefix jobs never enter a recovered inventory.
All three adapter changes still depend on the central finalizer and the
two-authoritative-absence rule. [Source contracts](../../docs/SOURCE_CONTRACTS.md)

## Workday coverage and scheduling

| Runs | Production outcome |
|---|---|
| #368–#371 | 45–46 Workday COMPLETE. #368 had 46 Workday and 347 other COMPLETE sources. |
| #372–#381 | Chromium installation failed on Ubuntu 26.04 before the company scan. These runs supply no source outcomes. |
| #382–#400 | 52–55 Workday COMPLETE except #396, which fell to 22 and rebounded at #397. #382 reached 397 total, the high in this window. |
| #401–#404 | Workday fell from 47 to 8, 2 and 0 on the same revision as #400. The old public report labeled 93, 104 and 106 transient HTTP failures in #402, #403 and #404. Per-POST telemetry was unavailable at onset. |
| #405–#422 | Repeated transient waves and accumulated source cooldowns. Workday reached 18 in #422. Changes arrived after the collapse had already occurred. |
| #423–#427 | #423 logged 88 rate-limit outcomes. The subsequent legacy throttle distinguished new rejections from provider pauses and prioritized expired cooldowns. #427 had 78 stored cooldowns, 13 cross-host deferrals, four queue deferrals and two fresh rate-limit outcomes. |
| #428–#440 | The recovery queue repeatedly deferred about 77–80 sources. #440 had 77 overflow, 13 cross-host deferrals, five stored cooldowns, two fresh physical 429s and 11 COMPLETE. |

The timing places the collapse before the later Workday implementation changes.
It identifies a transport failure wave on a fixed revision. The public logs
cannot identify its triggering upstream status distribution or provider
restriction. Later code changed attempted coverage through stored cooldowns,
a fixed recovery queue and cross-host backpressure. These explain why the
majority of today's incomplete Workday boards received zero POSTs in #440.
Identity and the 2,000-result partition contract remain separate requirements.
Of 108 boards, 59 have valid authoritative identity configurations. The 49
without valid identity recorded zero #440 completions. Among the 97 missing
boards, 47 have history under the current exact source-health key.

The prior recovery brief recorded Claude's offline reproduction of queue
starvation. The production history confirms repeated deferrals. The original
assessment was unavailable in this checkout. The adaptive lane now gives the
first eligible, affordable board in the rotating roster its reserved turn
even when the original head is held. It
makes unused reservation available to warm boards before other probes.
A warm board that sent a POST does not receive a second admission from this
change. The trial remains behind the exact approved profile digest, and the
workflow passes the two optional variables only to the dashboard update.
Physical limits and existing provider holds still apply. [Operations](../../docs/OPERATIONS.md#adaptive-workday-scheduler-review)

The cheapest historical recoveries include Solera Holdings, ENMAX, Hydro
Ottawa, Ovintiv and AESO at one POST each using their last COMPLETE count.
Bruce Power also had a one-POST floor and returned a physical 429 in #440,
so omit it from first-trial gain estimates. ConocoPhillips and Cenovus Energy
had two-POST floors and remain subject to current eligibility and inventory.
These are lower bounds on historical inventory. Current counts, partitioning
and restarts may raise cost.

Calix is the least expensive supported identity candidate. Its first-party link
spells the same board path as `External`, while production uses `external`
without authoritative identity evidence. The historical observations peaked at
14 jobs. The candidate preserves its `default` scope and completes an
11-record offline fixture in one POST. The reviewed canary can use at most
four physical requests, with route and ownership review before any activation.
CIBC, OMERS, Helm Operations and Dragonfly still need scope or ownership
evidence. Valeo has first-party tenant linkage and previous mutation with
roughly 50 historical listing POSTs, so it ranks behind Calix.
[Calix candidate](calix-candidate.yaml) · [Exact rollback](calix-rollback.yaml) ·
[Retained official link](calix-official-evidence.json)

### Telemetry required for profile approval

| Run | Trigger | Physical POSTs | 429s | p90 POST | COMPLETE Workday POSTs |
|---|---|---:|---:|---:|---:|
| #436 | Dispatch | 21 | 2 | 0.586 s | 19 for 10 boards |
| #437 | Dispatch | 33 | 2 | 0.680 s | 19 for 10 boards |
| #438 | Scheduled | 34 | 2 | 1.005 s | 19 for 10 boards |
| #439 | Dispatch | 29 | 2 | 0.765 s | 19 for 10 boards |
| #440 | Dispatch | 26 | 2 | 0.527 s | 24 for 11 boards |

All ten 429s lacked a `Retry-After` header. Some rejected boards returned
earlier 200s, including a combined 13 successful pages before the two
rejections in #438. Partial pages count toward physical load only. **Only #438
qualifies toward the required two scheduled receipts.** Review a second
normally scheduled run with the flag off. Match its receipt roster and
physical POST sequence to the exact production source keys, then compare
warm costs, rejected hosts, timings, provider deadlines and workflow duration.
The historical page estimates in the ledger apply only to capacity
planning and do not substitute for measured costs or a fresh receipt.

Use both scheduled receipts to set p90, per-key costs and a conservative
default for unknown costs. Up to 34 lane POSTs and 10 recovery POSTs is a
proposal based on the available sample. Review it against the second receipt
and reserve enough total traffic for the warm boards before approving it.
Reviewers must place that exact JSON in the checkout, approve its SHA-256 in
code, and explicitly enable it. Engineering ceilings of 1,000 lane POSTs
and 200 recovery POSTs do not establish production capacity.

## Coverage projections

Each gain below belongs to one #440 incomplete or failed source. The source
ledger names the two gain cohorts. The expected scenario assumes approved
activation of the initial trial. It uses three losses from #440's baseline,
the median across the 10 scheduled comparisons from #425 to #438. Each of
those runs missed Arctic Wolf, and the median non-Workday loss was two.
The downside uses the largest total measured loss in those comparisons, nine.
These are planning scenarios with zero production-verified gains.

| Initial rollout scenario | Non-Workday gains | Workday gains | Lost #440 COMPLETE | Projected total |
|---|---:|---:|---:|---:|
| Conservative | 0 | 0 | 9 | 354 |
| Expected | 2 | 3 | 3 | 365 |
| Optimistic | 6 | 7 | 0 | 376 |

The optimistic cohort needs nine recovery POSTs at the historical page floor.
It gives no credit to Calix or the three unreachable boards. At the current
200-recovery-POST engineering ceiling, holding historical inventory sizes
fixed, the cheapest 30 of the 47 Workday recoveries need at least 186 POSTs
and the cheapest 31 need 205.
Consequently, a single cold run with 30 recoveries, six non-Workday gains
and zero losses still reaches only **399**. A sustainable path needs greater
non-Workday gains or retained Workday recovery across runs, plus evidence that
the provider supports more traffic. With 41 Workday COMPLETE, 400 needs
359 non-Workday COMPLETE and 410 needs 369. The recent scheduled non-Workday
high was 360.

## Offline verification

- The full public offline suite passed 3,724 tests and 858 subtests. One test
  was skipped and 430 private-evidence tests were deselected. The only failure
  was the dashboard parent-source assertion about a `raw_data` projection.
  It also fails on the untouched #440 revision.
- Strict onboarding classified all 533 production contracts and the isolated
  Calix candidate `OK`. The seven planned canary selections were checked in
  list-only mode.
- The public-release secret scan, report links, coverage reconciliation,
  exact historical runtime reversals and `git diff --check` passed.

## Approval and rollout

1. Review the adapter commit first. Approve bounded non-persistent verification
   of Twilio (up to 43 physical GETs) and FANUC (up to 20 physical requests) on
   the exact existing source and scope, after checking current health holds.
   For xAI, SpaceX and Anysphere, approve one diagnostic GET per exact
   configured listing endpoint. A healthy first response needs independent
   full-inventory verification before it counts. For Amazon, use the next
   approved scheduled run to verify all configured terms. Use a separate
   targeted diagnostic cap if the failure repeats.
2. Approve the Deliveroo and Calix candidate checks independently. Deliveroo
   uses the exact [32-GET candidate contract](../recovery-2026-11-27/VALIDATION.md).
   Check the current production and candidate health keys and applicable host
   holds for Calix before its four-request canary. The exact Calix command is
   shown below. Review only verified candidates for promotion after exact
   `PASS_COMPLETE` and preserve the rollback rows. Apply the same checks to
   any later endpoint replacement.
3. Approve merging the default-off scheduler wiring after checking both
   repository variables are unset or disabled. Once the second scheduled
   receipt is available, approve a separate digest and traffic caps before
   setting `PING_WORKDAY_REVIEWED_PROFILE` and turning on
   `PING_WORKDAY_ADAPTIVE_SCHEDULER`. Start within the measured envelope and
   review the pilot before raising it. Clear the flag if a hold or budget is
   breached, absence authority is wrong, the workflow exceeds 45 minutes,
   physical 429s exceed twice the scheduled baseline, or COMPLETE drops more
   than ten below the comparison baseline.
4. Compare exact source gains and losses on each normal scheduled run. Track
   physical POSTs, 429s, holds, warm coverage, inventory contradictions and
   lifecycle audit counts. Require three consecutive scheduled runs with at
   least 400 authoritative COMPLETE of 533. Keep 410 as the operating target.

These commands use the current exact default scope. Review the source keys
and applicable holds first. Execute each only under its approved budget.
The three one-request runs diagnose the current listing response. Their
results alone do not establish replacement or completion authority.

```sh
python scripts/validate_source_integrity_canaries.py --company Twilio --source-scope default --request-budget 43 --run
python scripts/validate_source_integrity_canaries.py --company FANUC --source-scope default --request-budget 20 --run
python scripts/validate_source_integrity_canaries.py --company xAI --source-scope default --request-budget 1 --run
python scripts/validate_source_integrity_canaries.py --company SpaceX --source-scope default --request-budget 1 --run
python scripts/validate_source_integrity_canaries.py --company Anysphere --source-scope default --request-budget 1 --run
python scripts/validate_source_integrity_canaries.py --registry reports/recovery-2026-11-25/deliveroo-candidate.yaml --company Deliveroo --source-scope default --request-budget 32 --run
python scripts/validate_source_integrity_canaries.py \
  --registry reports/sustained-coverage-recovery/calix-candidate.yaml \
  --company Calix --source-scope default --request-budget 4 --run
```

Rebuild the evidence CSVs and telemetry summary from the archived run logs
with [reconcile.py](reconcile.py). It accepts a GitHub run metadata TSV and
local ZIPs named by run number. It checks all 63 successful scan rosters and
reconciles telemetry hosts, sequence counts, and terminal outcomes for the five
instrumented runs. The same-key history applies the current config loader to
each revision's registry inputs. Scope history counts all exact logical-scope
outcomes even when their provider definitions changed.
