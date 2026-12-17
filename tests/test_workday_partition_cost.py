"""Offline Workday CXS benchmarks and partition planner regressions."""

import hashlib
import json

import pytest
import requests

from scripts.public_ci_report import validate_public_event
from scripts.validate_source_integrity_canaries import BoundedSession, CanaryBudgetReached, _authority_fields
from src.scraper.company_careers.adapters import workday
from src.scraper.company_careers.models import adapter_exception_metadata
from src.scraper.company_careers.source_health import finalize_source_scan
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry
from src.scraper.company_careers.workday_throttle import WorkdayListingSession, WorkdayThrottle

from test_phase4_workday_protocol import Response, item, target


class FacetedInventory:
    """Every request exposes the CXS facet counts within its current snapshot."""

    def __init__(self, total, dimensions, *, root_facets=None, mutate=False):
        self.ids = set(range(total))
        self.dimensions = {
            dimension: {key: set(ids) for key, ids in groups.items()}
            for dimension, groups in dimensions.items()
        }
        self.root_facets = root_facets
        self.mutate = mutate
        self.root_requests = 0
        self.calls = []

    def post(self, url, *, json, headers, timeout):
        selected = json["appliedFacets"]
        offset = json["offset"]
        self.calls.append((selected, offset))
        ids = self.ids.copy()
        for facet, (value,) in selected.items():
            ids &= self.dimensions[facet][value]
        facets = [
            {
                "facetParameter": facet,
                "values": [
                    {"id": value, "count": len(ids & group)}
                    for value, group in groups.items()
                ],
            }
            for facet, groups in self.dimensions.items()
            if selected or self.root_facets is None or facet in self.root_facets
        ]
        if not selected:
            self.root_requests += 1
        changed = self.mutate and not selected and self.root_requests == 2
        if changed:
            removed = max(self.ids)
            added = removed + 1
            self.ids.remove(removed)
            self.ids.add(added)
            for groups in self.dimensions.values():
                for members in groups.values():
                    if removed in members:
                        members.remove(removed)
                        members.add(added)
        total = len(ids) + int(changed)
        return Response({
            "total": total, "facets": facets,
            "jobPostings": [item(index) for index in sorted(ids)[offset:offset + 20]],
        })


def overlapping():
    return FacetedInventory(2_080, {
        "locations": {"East": range(1_040), "West": range(1_040, 2_080), "Remote": range(520, 1_560)},
        "jobFamily": {"Professional": range(1_940), "Support": range(1_940, 2_080)},
    })


def recursive():
    return FacetedInventory(4_180, {
        "aLocation": {"A": range(2_050), "B": range(1_440, 3_490), "C": range(2_130, 4_180)},
        "bEmployment": {"E": range(1_990), "F": range(1_990, 4_180)},
        "cRegion": {"X": range(1_000), "Y": range(1_000, 3_180), "Z": range(3_180, 4_180)},
    })


def nested(*, mutate=False):
    return FacetedInventory(4_200, {
        "top": {"A": range(2_100), "B": range(2_100, 4_200)},
        "fan": {f"Fan{offset}": range(offset, offset + 700) for offset in range(0, 4_200, 700)},
        "fine": {f"Fine{offset}": range(offset, offset + 1_050) for offset in range(0, 4_200, 1_050)},
    }, root_facets={"top"}, mutate=mutate)


def run(session, **limits):
    result = workday.fetch_jobs(session, target(**limits))
    finalize_source_scan(
        result.scan, jobs_collected=len(result.jobs),
        inventory_items_collected=len(result.inventory_items),
    )
    return result


def authoritative(result):
    return _authority_fields(result.scan, target())["authoritative_for_absence"]


def inventory_digest(result):
    # Verify the stable IDs, immutable attributes and exact public URLs.
    rows = sorted((j.job_id, j.title, j.location, j.url, j.source) for j in result.jobs)
    return hashlib.sha256(json.dumps(rows).encode()).hexdigest()


def benchmark():
    rows = {}
    for make in (overlapping, recursive):
        session = make()
        result = run(session)
        rows[make.__name__] = {
            "physical_posts": len(session.calls),
            "duplicate_rows": result.scan["duplicate_rows_across_partitions"],
            "authority": authoritative(result),
            "inventory_size": len(result.inventory_items),
            "inventory_digest": inventory_digest(result),
        }
    return rows


@pytest.mark.parametrize("make,posts", [(overlapping, 106), (recursive, 213)])
def test_cost_planner_prefers_fewer_physical_posts_and_preserves_inventory(make, posts):
    session = make()
    result = run(session)
    assert authoritative(result)
    assert {j.job_id for j in result.jobs} == {f"R{100000 + index}" for index in session.ids}
    assert session.calls[-1] == ({}, 0)
    assert result.scan["workday_traversals"] == [{
        "traversal": 1, "root_posts": 1, "partition_posts": posts - 2,
        "listing_posts": 0, "validation_posts": 1, "physical_posts": posts,
        "duplicate_rows": 0, "mutation_restart": False, "collection_changed": False,
    }]
    assert len(session.calls) == posts


def test_pending_siblings_reserve_states_and_requests():
    session = nested()
    result = run(session, workday_max_partitions=7, workday_request_budget=216)
    assert authoritative(result)
    assert len(session.calls) == 216
    assert all("fan" not in facets for facets, _ in session.calls)
    assert result.scan["partition_count"] == 7

    # The root lower bound fits. Once the second child's higher cost is known,
    # its leaf requests must stop before using the root-validation reservation.
    session = nested()
    result = run(session, workday_max_partitions=7, workday_request_budget=215)
    assert not authoritative(result)
    assert result.scan["stop_reason"] == "workday_request_budget_exhausted"
    assert len(session.calls) == 109
    assert session.calls[-1] == ({"top": ["B"]}, 0)


def test_recursive_estimate_cannot_rule_out_a_feasible_plan():
    session = nested()
    result = run(session, workday_request_budget=214)
    assert authoritative(result)
    assert len(session.calls) == 214
    assert any("fan" in facets for facets, _ in session.calls)


def test_infeasible_root_reserves_validation_before_any_leaf_posts():
    session = overlapping()
    result = run(session, workday_request_budget=105)
    assert len(session.calls) == 1
    assert result.scan["workday_traversals"][0]["validation_posts"] == 0
    assert result.scan["stop_reason"] == "workday_request_budget_exhausted"
    assert not authoritative(result)


def test_equal_facet_count_sum_does_not_prove_disjoint_membership():
    session = FacetedInventory(2_080, {
        "locations": {"First": range(1_040), "Second": range(1_020, 2_060)},
    })
    result = run(session)
    assert result.scan["workday_traversals"][0]["duplicate_rows"] == 20
    assert result.scan["workday_traversals"][0]["validation_posts"] == 1
    assert result.scan["stop_reason"] == "workday_partition_contradiction"
    assert not authoritative(result)


def test_mutation_has_two_independently_metered_traversals():
    session = nested(mutate=True)
    result = run(session)
    costs = result.scan["workday_traversals"]
    assert authoritative(result)
    assert [cost["physical_posts"] for cost in costs] == [214, 214]
    assert [cost["validation_posts"] for cost in costs] == [1, 1]
    assert [cost["collection_changed"] for cost in costs] == [True, False]
    assert [cost["mutation_restart"] for cost in costs] == [False, True]
    assert result.scan["collection_restart_count"] == 1
    assert result.scan["stable_ids_removed_after_restart"] == 1
    assert result.scan["stable_ids_added_after_restart"] == 1
    assert len(session.calls) == 428
    assert {j.job_id for j in result.jobs} == {f"R{100000 + index}" for index in session.ids}


def test_public_traversal_meter_excludes_held_posts(monkeypatch):
    class LocalThrottle(WorkdayThrottle):
        def admit(self, host):
            raise workday.WorkdayRateLimit("local hold")

    telemetry = []
    session = WorkdayListingSession(LocalThrottle())
    session.telemetry_source = 1
    session.telemetry = WorkdayTelemetry(
        lambda kind, **data: telemetry.append({"v": 1, "type": kind, **data})
    )

    def unexpected_post(*args, **kwargs):
        raise AssertionError("a deferred POST reached requests.Session.send")

    monkeypatch.setattr(requests.Session, "send", unexpected_post)
    try:
        with pytest.raises(workday.WorkdayRateLimit):
            run(session)
    finally:
        session.close()
    event, = [event for event in telemetry if event["type"] == "workday_traversal"]
    assert event["root_posts"] == event["physical_posts"] == 0
    assert validate_public_event(event) == event
    assert validate_public_event({**event, "physical_posts": 1}) is None
    assert validate_public_event({**event, "facet_value": "unreviewed"}) is None


def test_meter_excludes_posts_rejected_by_the_outer_budget(monkeypatch):
    class NoWaitThrottle(WorkdayThrottle):
        def admit(self, host):
            return None

    sent = []

    def send(self, request, **kwargs):
        sent.append(request)
        response = requests.Response()
        response.status_code = 200
        response.url = request.url
        response._content = json.dumps({"total": 21, "jobPostings": [item(i) for i in range(20)]}).encode()
        return response

    monkeypatch.setattr(requests.Session, "send", send)
    with BoundedSession(1, NoWaitThrottle()) as session:
        with pytest.raises(CanaryBudgetReached) as exc:
            run(session)
    assert len(sent) == session.requests_started == 1
    traversal, = adapter_exception_metadata(exc.value)["workday_traversals"]
    assert (traversal["root_posts"], traversal["listing_posts"], traversal["physical_posts"]) == (1, 0, 1)


def test_partition_telemetry_reports_costs_and_leaf_utilization_without_provider_values(monkeypatch):
    class NoWaitThrottle(WorkdayThrottle):
        def admit(self, host):
            return None

    board = nested()
    events = []

    def send(self, request, **kwargs):
        fixture = board.post(request.url, json=json.loads(request.body), headers={}, timeout=20)
        response = requests.Response()
        response.status_code = 200
        response.url = request.url
        response._content = json.dumps(fixture.json()).encode()
        return response

    monkeypatch.setattr(requests.Session, "send", send)
    with WorkdayListingSession(NoWaitThrottle()) as session:
        session.telemetry_source = 1
        session.telemetry = WorkdayTelemetry(
            lambda kind, **fields: events.append({"v": 1, "type": kind, **fields})
        )
        result = run(session, workday_request_budget=214)

    assert authoritative(result)
    assert len(board.calls) == 214
    decisions = [event for event in events if event["type"] == "workday_partition_decision"]
    assert [event["depth"] for event in decisions] == [1, 2, 2]
    assert [event["parent_rows"] for event in decisions] == [4200, 2100, 2100]
    first, = decisions[0]["candidates"]
    assert first == {
        "dimension": "sha256:" + hashlib.sha256(b"top").hexdigest()[:16],
        "values": 2, "memberships": 4200, "recursive_children": 2, "minimum_posts": 212,
        "estimated_posts": 214, "minimum_states": 6, "rejection": None, "selected": True,
    }
    selected, rejected = decisions[1]["candidates"]
    assert selected["selected"] and rejected["rejection"] == "requests"
    leaves, = [event for event in events if event["type"] == "workday_partition_leaves"]
    assert {key: leaves[key] for key in ("leaves", "pages", "rows", "single_page_leaves", "unique_rows")} == {
        "leaves": 6, "pages": 210, "rows": 4200, "single_page_leaves": 0, "unique_rows": 4200,
    }
    cost = {event["node"]: event for event in events if event["type"] == "workday_partition_cost"}
    assert {node: (row["physical_posts"], row["budget_used"], row["completed_leaves"])
            for node, row in cost.items()} == {1: (212, 212, 6), 2: (105, 105, 3), 6: (105, 105, 3)}
    assert all(validate_public_event(event) == event for event in [*decisions, leaves, *cost.values()])
    assert validate_public_event({**decisions[0], "candidates": [{**first, "dimension": "tenantKey"}]}) is None
    assert validate_public_event({**decisions[0], "candidates": [{**first, "value": "PrivateID"}]}) is None
    assert validate_public_event({**leaves, "unique_rows": 4201}) is None


if __name__ == "__main__":
    print(json.dumps(benchmark(), indent=2, sort_keys=True))


@pytest.mark.parametrize("allowance,expected", [(105, 1), (106, 106)])
def test_lane_capacity_includes_root_recheck(monkeypatch, allowance, expected):
    class NoWaitThrottle(WorkdayThrottle):
        def admit(self, host):
            return None

    board = overlapping()

    def send(self, request, **kwargs):
        fixture = board.post(request.url, json=json.loads(request.body), headers={}, timeout=20)
        response = requests.Response()
        response.status_code = 200
        response.url = request.url
        response._content = json.dumps(fixture.json()).encode()
        return response

    monkeypatch.setattr(requests.Session, "send", send)
    with WorkdayListingSession(NoWaitThrottle()) as session:
        session.remaining_listing_posts = lambda: allowance - len(board.calls)
        result = run(session)
    assert len(board.calls) == expected
    assert authoritative(result) == (allowance == 106)
    if authoritative(result):
        assert inventory_digest(result) == inventory_digest(run(overlapping()))
