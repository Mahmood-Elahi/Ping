# Workday recovery admission

Runs #436 and #437 were manually triggered via `workflow_dispatch`. Both completed 10 of 108 Workday sources. Each had 14 cross-host deferrals and 78 recovery-overflow deferrals. The existing lane stopped making progress after the second 429 across hosts. Raw request latency was below the one-second spacing floor at p90 in both runs.

| Run | COMPLETE | POSTs | 429s | POST median / p90 / max | Company scan | Supabase sync |
|---|---:|---:|---:|---|---:|---:|
| [436](https://github.com/Mahmood-Elahi/Ping/actions/runs/46589746138) | 366/533 | 21 | 2 | 0.365 / 0.586 / 0.627 s | 897 s | 272 s |
| [437](https://github.com/Mahmood-Elahi/Ping/actions/runs/46721844359) | 358/533 | 33 | 2 | 0.526 / 0.680 / 0.914 s | 1,036 s | 315 s |

Run 436 received both 429s on first POSTs. In 437 Silicon Labs and RBC received four and eight successful preceding pages. All four responses lacked `Retry-After`, so the existing 60-second fallback applied. Run 437's entire workflow took 29m 23s.

## Admission and limits

- Keep one serial CXS lane with a one-second start gap and the existing 60-second cross-host pause followed by the existing three-second pacing window. Honor the latest applicable provider and stored source/host deadlines. Allow at most 120 seconds of waiting through shared pauses.
- Prefer recently authoritative boards. Reserve slots and estimated time for an affordable recovery board from the rotating exact-source roster. Admit subsequent boards by estimated cost with rotating ties. A board that cannot fit is deferred, leaving its capacity to smaller boards. The reservation is bounded by the recovery ceiling and half the lane ceiling.
- A physical 429 abandons that traversal, including later-page 429s. The next permitted scan starts over at offset zero and independently proves the inventory. All physical 429s, including those after 200s and on warm boards, count toward the four-rejection recovery cutoff. Unfinished boards have zero absence authority.
- Keep 200 recovery POSTs and 1,000 lane POSTs as hard ceilings. The two samples stopped after 21 and 33 POSTs and provide no evidence to approve traffic near either ceiling. Activation requires an exact approved profile with two reviewed scheduled runs and both actual caps. The two manually triggered runs provide diagnostic evidence only.
- Reduce the lane limit from 1,500 to 1,200 seconds. The Workday process must also exit by 40 minutes after the dashboard starts, with at least 20 minutes less workflow setup time left under the existing 60-minute Actions cap. In #437 ranking, sync, readback and publishing took about six minutes; the reservation allows headroom for those stages. Workday runs alongside other providers. The process deadline covers stalled transport, with a bounded timeout passed to requests.

## Non-Workday collection mutation

Both logs report collection mutation for Morgan Stanley, JPMorgan Chase, Fortinet and Oracle. Run 436 also reports Uber. Run 437 also reports Lam Research, John Deere, ABB, Mercado Libre, ExxonMobil and PCL Construction. Multiple adapter families use mutable offset or window traversal. The shared completeness contract distinguishes inconsistent totals and overlapping/repeated IDs from proven terminal pages. The public logs omit per-page receipts, so they cannot establish the individual trigger or determine whether the provider data actually changed.

A shared restart bug was reproducible offline. Explicit adapter results carried their own evidence, while the helper consulted the session sidecar. A missing or stale sidecar could suppress a valid restart or contaminate its result. The helper now uses each explicit traversal's metadata and clears the sidecar before restarting. A successful replacement relies on its own inventory and terminal evidence. Repeated mutation still grants zero absence authority, and the traversals are never combined.

## Offline capacity

The simulation uses 39 historically complete Workday boards joined by exact configured identity and the 10 warm boards retained in the historical baseline. It holds 359 other completions constant, the #434 baseline. It uses lower-bound page counts, 1.5 seconds per physical POST, and two spread-restriction scenarios that can reject a board after successful pages. Simulated completions therefore depend on inventory still fitting those page counts and genuine terminal evidence.

| Cold scenario | Median POSTs | Median lane seconds | Median added COMPLETE | Median total on historical baseline |
|---|---:|---:|---:|---:|
| Healthy | 211 | 316.5 | 27 | 396 |
| 10% of recovery hosts restricted | 210 | 324.75 | 24 | 393 |
| 20% of recovery hosts restricted | 95.5 | 231 | 14 | 383 |
| Provider-wide recovery restriction | 23 | 96 | 0 | 369 |

The cheapest 31 historical recoveries alone need at least 321 recovery POSTs. The cheapest 34 needed against run 436 need at least 455. A 200-recovery-POST cold run has a theoretical maximum of 27 gains at those sizes. Against run 437, recovering all 39 in the historical join would still leave a shortfall of three if non-Workday coverage held flat.

In repeated simulations on the historical baseline, a 33-POST lane had late-run medians of 378 healthy and 376 with 10% host restriction. At 500 POSTs the medians were 403 and 400.5, reaching 400 in 11 and 5 of 12 runs respectively. At the engineering maximum with 20% host restriction, the late-run median was 393.5. These are modeled sensitivity points, with no measured production support for the higher caps. Sustained 400+ requires both more Workday throughput and recovery of the weakest non-Workday runs.

The scheduler remains disabled by default. After review of two scheduled runs, a separate rollout change must approve the exact profile digest. For an authorized trial, compare exact per-run COMPLETE counts and rate-limit receipts before raising the reviewed caps. The flag and local profile settings are documented in [Operations](../../docs/OPERATIONS.md#adaptive-workday-scheduler-review).

Reproduce the model with `python scripts/simulate_workday_admission.py`. Its [historical counts](historical-job-counts.json) come from [run 368](https://github.com/Mahmood-Elahi/Ping/actions/runs/41366186527) and [run 434](https://github.com/Mahmood-Elahi/Ping/actions/runs/46383442309).
