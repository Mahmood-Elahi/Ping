# Recovery portfolio after run #440

[Current 533-source ledger](recovery-ledger.csv) · [Run history and original baseline](../REPORT.md) · [Initial bounded receipts](bounded-results.json) · [Follow-up bounded receipts](additional-bounded-results.json)

Seven sources passed strict, non-persistent verification. Four staged patches
reproduce the exact effective configurations exercised by those checks. The
regression suite applies the four patches to a temporary copy of the registry
and overlay, compares all 533 effective contracts, and reverses the patches.

| Source | Strict receipt | Activation and rollback |
|---|---:|---|
| Twilio | 110 jobs, 21 GETs on the strict candidate, 43 cumulative GETs | [Activation patch](twilio-activation.patch), [original registry row](rollback.yaml) |
| Deliveroo | 208 jobs, 11 GETs | [Registry and overlay patch](deliveroo-activation.patch), [original configuration](../../recovery-2026-11-25/deliveroo-rollback.yaml) |
| SpaceX | 3,277 jobs, 21 GETs on the revised candidate | [Activation patch](spacex-activation.patch), [original registry row](rollback.yaml) |
| Shopify | 113 jobs, one GET on the new exact counted-role variant | [Activation patch](shopify-activation.patch), [original registry row](rollback.yaml) |
| Carbon Upcycling | 2 jobs, 3 GETs | Existing exact Deel contract with the terminal-evidence fix |
| SECURE Energy Services | 41 jobs, one GET after the fix, three cumulative GETs | Existing exact iCIMS contract with the single-page header fix |
| Hexagon / NovAtel | 8 jobs, one GET after the fix, three cumulative GETs | Existing exact iCIMS contract with the single-page header fix |

The runtime batches fix a missed independent restart in Eightfold, iCIMS and
reviewed SuccessFactors when a repeated page also proves a changed inventory
total. A repeated page with no independent drift remains non-authoritative.
Deel now publishes terminal evidence only after validating its exact atomic
ItemList and rejecting conflicting totals or continuation. The legacy iCIMS
adapter recognizes an exact, indexed one-page results header and excludes
script translations from its empty-list evidence. Atlassian now checks that
the application URL for its two newly observed iCIMS hosts agrees with the
paired posting URL. The repaired adapter replayed all 222 saved rows. A
fresh strict canary remains pending. Shopify's opt-in variant
reconciles the named embedded role collection, the rendered total and exact
stable UUID paths. SpaceX uses the existing exact apply template to require
the same posting ID in the path and `gh_jid`. ADP identifies its provider
maintenance redirect before following it. Workday nested facets now leave
capacity for pending sibling states within the same traversal bound.

The [eleven isolated candidates](candidates.yaml) and [retained first-party
bindings](official-observations.json) include seven newly reviewed Workday
boards, in addition to the separate [Calix candidate](../calix-candidate.yaml).
QNX, Samsung Electronics and EllisDon retain their existing exact board
scopes. Sierra Space requires an ownership crosswalk before changing tenants.
Valeo needs a larger reviewed budget and a stable traversal. Nvidia and
Johnson Electric have first-party links to their already configured exact
boards. The Calix check stopped after the first physical 429. FANUC returned an ADP maintenance
redirect. The old xAI and Anysphere endpoints returned 404. Chemelex's binding
validated, but its reported inventory of 67 included two duplicate requisitions
and a nonvirtual posting with no structured location in either listing or
detail. Those sources earned zero coverage credit. [Bounded response diagnostics](response-diagnostics.json)

## Coverage accounting

| Scenario from #440 | New sources credited in scenario | Total holding #440 sources fixed |
|---|---|---:|
| Conservative | None | 363 |
| Expected after approved rollout | Seven strict passes above | 370 |
| Optimistic after additional verification | Seven strict passes plus Amazon and Atlassian | 372 |

The 10 historical scheduled comparisons near #440 lost a median of three
baseline COMPLETE sources and a maximum of nine. Applying those losses to
the expected and conservative scenarios yields 367 and 354. There are zero
new production-verified completions. The ledger gives no projected gains to
the shared mutation fixes without a source-specific receipt, to overlapping
remediations or to provider-held boards.

Forty-seven unresolved Workday boards previously reached COMPLETE under their
current exact health keys. Their 30 cheapest historical inventory counts
imply at least 186 physical POSTs. That floor alone is over five times the
entire #438 Workday lane. In #440, 77 boards were deferred by the queue and
13 by cross-host backpressure. Both groups received zero POSTs. Those
deferrals leave present provider acceptance unmeasured. The other remaining
opportunities need exact employer and scope, indexed terminal evidence,
provider-authorized access, or rejection receipts as specified by source in
the ledger.

ENMAX's exact historically complete board returned 429 on its first approved
POST after its stored hold had expired. The batch stopped before Solera and
Hydro Ottawa. Their current provider eligibility remains unmeasured. The
historical floor of one POST for each describes previously returned inventory.
The approved non-persistent check adds no scheduled profile receipt and earns
no coverage credit. [Low-cost Workday receipt](additional-bounded-results.json)

Chef Robotics returned a client-rendered Gem shell without a terminal job
collection. ATCO's eight-GET listing check reproduced the missing apply URL
for P-100020 and collected 79 of 90 reported jobs. The exact official detail
page has been identified and its application-route check remains pending.
[Additional source receipts](additional-bounded-results.json)

## Approval and rollout

1. Approve the four activation patches and the tested adapter commits for
   merge. Apply both Deliveroo hunks together. Record old and new health keys
   for changed contracts and preserve the exact rollbacks. Shopify keeps the
   canonical careers route and `default` scope. Reconcile any overlapping old
   and new posting UUIDs exactly. Validate the 533-source effective registry
   with strict offline onboarding. Keep the Workday flag disabled.

   ```bash
   git apply --check reports/sustained-coverage-recovery/portfolio/*-activation.patch
   git apply reports/sustained-coverage-recovery/portfolio/*-activation.patch
   python scripts/validate_source_integrity.py --strict-onboarding --retained-pattern __no_retained_coverage__
   ```

   Add the exact registry and overlay reversal to the historical activation
   validators in the promotion change. The staged patches have been checked
   against the effective registry and canary targets. The historical registry
   validators still need the promotion reversal registered before the full
   suite can pass with those patches applied. Verify the frozen predecessor
   hashes and submit the applied config changes with the adapter commits for
   CI and review. Merge after approval and use the next normal production
   workflow run to deploy and verify it.
2. Verify the seven exact source keys, jobs, inventory and terminal evidence on
   the first normal scheduled run after approval. Record Amazon's term and
   request outcome if it fails again. For the remaining external cohorts, use
   the source-specific gates in the ledger. Chemelex needs provider evidence
   for the rejected posting. FANUC and Calix remain subject to provider
   availability and cooldowns. xAI and Anysphere need exact replacement-scope
   evidence before a new canary or source transition.

3. Collect the second successful scheduled, flag-off telemetry archive from
   the same workflow. Dispatch runs are outside this evidence gate. Use the
   following commands once the second scheduled run number and archive are
   available. The 30/5 POST values are proposed ceilings that must fit both
   receipts. The generator rejects an envelope that would consume capacity
   needed by the largest observed COMPLETE-board load.

   ```bash
   python reports/sustained-coverage-recovery/reconcile.py run-index.tsv archives scheduled-receipts.json \
     --scheduled-workday-run 438 --scheduled-workday-run "$SECOND_SCHEDULED_RUN"
   python scripts/prepare_workday_admission_profile.py scheduled-receipts.json \
     reports/sustained-coverage-recovery/source-ledger.csv \
     --lane-posts 30 --probe-posts 5 --unknown-board-posts 2 > proposed-profile.json
   sha256sum proposed-profile.json
   ```

   #438 recorded 34 physical POSTs, 19 consumed by its 10 COMPLETE boards,
   two 429s and a 1.005-second p90. Review both receipts, exact source keys,
   warm-board reservation, rejects, deadlines, and runtime before separately
   approving a profile digest and enabling `PING_WORKDAY_ADAPTIVE_SCHEDULER`
   with `PING_WORKDAY_REVIEWED_PROFILE`. The profile preparation is ready and
   the approval digest list is empty.
4. Compare normal scheduled runs by exact source key. Record jobs and terminal
   counts, first/replacement inventory evidence for recurring mutations,
   physical Workday POSTs, 429s, holds, warm-board coverage and any lifecycle
   changes. Verify two successive authoritative absences before removal.
   Revert the exact activation patches for any introduced source regression.
   For the Workday pilot, clear the flag on any hold or traffic-cap breach,
   invalid absence authority, runtime over 45 minutes, more than twice the
   scheduled baseline 429s, or a drop of over ten COMPLETE sources. Track the
   objective across three consecutive scheduled runs at 400/533 or higher,
   with 410 as the operating target.
