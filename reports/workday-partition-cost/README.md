# Workday partition cost benchmarks

These results compare main at e57ab1fd with the cost-aware planner. Both revisions ran the same tenant-neutral synthetic CXS fixtures through the real adapter and central canary authority gate. The fixture counts actual mocked POSTs and hashes the returned stable IDs, titles, locations, exact public URLs and source names. Both implementations returned identical authoritative inventories.

| Fixture | Unique inventory | Main POSTs | Cost-aware POSTs | Reduction | Main / cost-aware duplicate rows |
| --- | ---: | ---: | ---: | ---: | ---: |
| Overlapping facets | 2,080 | 158 | 106 | 32.9% | 1,040 / 0 |
| Recursive facets with overlap | 4,180 | 314 | 213 | 32.2% | 1,970 / 0 |

| Fixture | Inventory SHA-256 on both revisions |
| --- | --- |
| Overlapping | f95061f37dd632c456f7805d90f725fa944e0cd2500a7f850f9392ec794841b9 |
| Recursive | 037c875ec137e3d6cf60a1f95f98137346a98d93617d6e1380e475cda3db7ded |

A leaf costs the sum of the required 20-row pages for its advertised membership. The planner charges each membership, including when provider facet counts imply overlaps. Count equality alone cannot establish disjointness or coverage. For a cap-bound child the lower bound includes its probe and enough pages and leaf states to cover its advertised count. The ranking estimate adds partial-page overhead for unknown splits. Only the lower bound can rule out a plan. Sibling reservations cover unavoidable requests and states, and one POST is reserved for the mandatory fresh root recheck. An impossible plan fails incomplete.

Traversal telemetry reports root, ordinary listing, partition and validation POSTs as separate counts. It also records duplicates detected in the traversal, whether a mutation was detected and whether the traversal was a mutation replacement. A locally denied request contributes zero physical POSTs. Provider responses and facet values stay outside this telemetry. Root catalog probes and validation pages have their own POST counts and are excluded from duplicate-row counts.

Run the benchmark module with the revision under test on PYTHONPATH. This works with main and the candidate using the same test file and sibling fixture module. The unit tests exercise identity, mandatory validation, insufficient budget, pending sibling reservations, contradictory membership and mutation restarts. [Executable fixture](../../tests/test_workday_partition_cost.py)

Revert the single PR commit to restore the previous planner and reporting schema. [Sealed byte-exact runtime reversal for historical validators](runtime-reversal.json)
