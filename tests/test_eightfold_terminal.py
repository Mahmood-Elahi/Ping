"""Synthetic Eightfold terminal receipts and offline revision comparison."""
from argparse import Namespace
from copy import deepcopy
from dataclasses import asdict
from datetime import datetime, timezone
from inspect import signature
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from types import SimpleNamespace
from unittest.mock import patch

import pytest
import requests

from scripts import update_student_dashboard as dashboard
from scripts.public_ci_report import PublicCIReporter, read_public_event_line, validate_public_event
from scripts.run_public_ci_step import _PublicReportRenderer, _read_public_events
from src.scraper.company_careers.adapters import eightfold
from src.scraper.company_careers.listing_completion import ListingPageBudget
from src.scraper.company_careers.models import AdapterError, adapter_exception_metadata
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import ADAPTERS
from src.scraper.company_careers.source_cooldown import reconcile_source_health, source_health_key
from src.scraper.company_careers.student_roles import configure_student_targets
from src.scraper.company_careers.workday_throttle import WorkdayListingSession
from test_eightfold import payload, position


AS_OF = datetime(2026, 12, 7, tzinfo=timezone.utc)
EMPLOYERS = ("Infineon Technologies", "Microsoft", "Eaton")
LEGACY_EXAMPLES = json.loads(
    (Path(__file__).parent / "fixtures/eightfold_terminal_v1.json").read_text()
)["examples"]


def _page(total, ids):
    return 200, payload([
        position(i, name=f"Software Engineer Intern {i}" if i % 2 else f"Director {i}")
        for i in ids
    ], count=total)


P1 = range(1, 11)
P2 = range(11, 21)
CASES = {
    "one_page": [_page(3, range(1, 4))],
    "zero": [_page(0, [])],
    "expanded": [_page(133, range(start, min(start + 10, 134))) for start in range(1, 134, 10)],
    "restart": [_page(70, P1), _page(69, P2), _page(3, range(101, 104))],
    "second_mutation": [_page(70, P1), _page(69, P2), _page(70, P1), _page(69, P2), _page(69, [])],
    "overlap": [_page(22, P1), _page(22, range(10, 20)), _page(3, range(101, 104))],
    "duplicate": [_page(2, [1, 1])],
    "repeated": [_page(25, P1), _page(25, P1)],
    "repeated_drift": [_page(25, P1), _page(24, P1), _page(3, range(101, 104))],
    "mutation_with_duplicate": [_page(25, P1), _page(24, [11, 11])],
    "budget_cap": [_page(10001, P1), _page(10001, P2)],
    "shared_budget": [_page(70, P1), _page(69, P2), _page(20, P1)],
    "no_replacement_pages": [_page(70, P1), _page(69, P2)],
    "failed_replacement": [_page(70, P1), _page(69, P2), (403, {})],
    "short": [_page(70, range(1, 4))],
    "retry": [(503, {}), _page(3, range(1, 4))],
    "missing_total": [(200, {"status": 200, "data": {"positions": [], "token": "SECRET"}})],
    # Provider-controlled strings from this rejected item must stay private.
    "bad_record": [(200, payload([
        position(1, name="SECRET", positionUrl="https://private.test/?token=SECRET")
    ], count=1))],
    "cooldown": [],
}


def exercise(target, scenario, path, *, previous=None):
    """Use the dashboard's actual scanner/session and fixtures at the send boundary."""
    path.touch()
    reporter = PublicCIReporter(path)
    responses = iter(CASES[scenario])
    sends, sessions, adapter_results, sleeps = [], [], [], []
    session_init = WorkdayListingSession.__init__
    scan_adapter = ADAPTERS["eightfold"]

    def recorded_init(session, throttle):
        sessions.append((type(session).__name__, type(throttle).__name__))
        session_init(session, throttle)

    def send(_adapter, request, **kwargs):
        sends.append((request.method, request.url, dict(request.headers), kwargs["timeout"]))
        status, content = next(responses)
        response = requests.Response()
        response.status_code = status
        response.headers["content-type"] = "application/json"
        response._content = json.dumps(content).encode()
        response.url = request.url
        response.request = request
        return response

    def fetch(session, current, timeout):
        try:
            output = scan_adapter(session, current, timeout)
        except Exception as error:
            metadata = adapter_exception_metadata(error)
            adapter_results.append((type(error).__name__, dict(metadata or {})))
            raise
        adapter_results.append(([asdict(job) for job in output.jobs], dict(output.scan)))
        return output

    args = Namespace(
        audit=False, dry_run=False, as_of=None, include_new_grad=False, locations=[], max_jobs=None,
    )
    options = {"dashboard_deadline": 2400} if "dashboard_deadline" in signature(dashboard.build_pipeline).parameters else {}
    if previous is None:
        previous = (
            {source_health_key(target): {"cooldown_until": "2026-12-08T00:00:00Z"}}
            if scenario == "cooldown" else {}
        )
    budget = {"shared_budget": 3, "no_replacement_pages": 2}.get(scenario, 1000)

    with (
        patch.dict(os.environ, {
            "GITHUB_EVENT_NAME": "schedule",
            "PING_WORKDAY_RECOVERY_IDENTITY_GATE": "true",
            "PING_WORKDAY_ADAPTIVE_SCHEDULER": "false",
            "PING_WORKDAY_POST_PAUSE_TRIAL": "false",
        }),
        patch.object(requests.adapters.HTTPAdapter, "send", send),
        patch.object(WorkdayListingSession, "__init__", recorded_init),
        patch.dict(ADAPTERS, {"eightfold": fetch}),
        patch.object(eightfold, "time", SimpleNamespace(sleep=sleeps.append)),
        patch.object(eightfold, "ListingPageBudget", lambda: ListingPageBudget(budget)),
    ):
        pipeline = dashboard.build_pipeline(
            args, [target], None, as_of=AS_OF, source_health=previous,
            result_observer=reporter.company_result, **options,
        )
        scanner = pipeline.company_careers_scanner
        result, = scanner.scan(
            keywords=pipeline.keywords, locations=pipeline.locations,
            job_filter=pipeline.company_careers_job_filter,
            location_filter=pipeline.company_careers_location_filter,
        ).results
        reporter.company_result(result)  # Same source gets one receipt even on a repeat notification.

    events, rejected = _read_public_events(path)
    assert not rejected
    receipt = next((event for event in events if event["type"] == "eightfold_terminal"), None)
    assert next(responses, None) is None
    assert len(sends) == len(CASES[scenario])
    for _, metadata in adapter_results:
        for key in (
            "eightfold_terminal", "get_attempts", "positions_walked",
            "page_anomaly", "interrupted_stage",
        ):
            metadata.pop(key, None)
    behavior = {
        "adapter": (scan_adapter.__module__, scan_adapter.__name__),
        "selected_platform": target.platform,
        "identity_gate": scanner.workday_recovery_identity_gate,
        "sessions": sessions,
        "sends": sends,
        "sleeps": sleeps,
        "adapter_results": adapter_results,
        "coverage": result.to_coverage_dict(),
        "normalized": [asdict(job) for job in result.normalized_jobs],
        "retained": [asdict(job) for job in result.jobs],
        "inventory": [asdict(item) for item in result.inventory_items],
        "health": reconcile_source_health([result], previous, as_of=AS_OF),
        "company_events": [event for event in events if event["type"] == "company"],
    }
    assert len(behavior["company_events"]) == 1
    if receipt is not None:
        assert sum(event["type"] == "eightfold_terminal" for event in events) == 1
    return behavior, receipt


@pytest.fixture(scope="module")
def employers():
    return {
        item.name: item for item in configure_student_targets(
            load_target_companies(apply_reliability_repairs=True)
        ) if item.name in EMPLOYERS
    }


@pytest.mark.parametrize("scenario", CASES)
def test_receipt_preserves_exact_traversal_evidence(employers, scenario, tmp_path, capsys):
    report_path = tmp_path / "events.jsonl"
    behavior, receipt = exercise(employers[EMPLOYERS[0]], scenario, report_path)
    assert receipt is not None
    assert receipt["absence_authority"] == behavior["coverage"]["authoritative_for_absence"]
    assert receipt["coverage"] == behavior["company_events"][0]["status"]
    assert receipt["stop_reason"] == behavior["coverage"]["stop_reason"]
    assert receipt["jobs_retained"] == len(behavior["retained"])
    traversals = [receipt[key] for key in ("initial", "replacement") if receipt[key] is not None]
    assert sum(item["get_attempts"] for item in traversals) == len(behavior["sends"])
    assert receipt["restarted"] == (len(traversals) == 2 if traversals else None)

    initial, replacement = receipt["initial"], receipt["replacement"]
    if scenario == "cooldown":
        assert initial is None and receipt["enumeration_complete"] is None
        assert receipt["inventory_items"] is None and receipt["jobs_collected"] is None
    else:
        assert receipt["inventory_items"] == len(behavior["inventory"])
        assert receipt["jobs_collected"] == behavior["coverage"]["jobs_collected"]
    if scenario in {"one_page", "zero", "expanded", "retry"}:
        expected = {"one_page": 3, "zero": 0, "expanded": 133, "retry": 3}[scenario]
        assert initial["first_page_total"] == initial["last_observed_total"] == expected
        assert initial["positions_walked"] == initial["normalized_jobs"] == expected
        assert receipt["enumeration_complete"] is True and receipt["absence_authority"]
    if scenario == "expanded":
        assert initial["budget"]["normal_pages"] == 2
        assert initial["budget"]["effective_pages"] == initial["pages_requested"] == 14
    if scenario == "retry":
        assert initial["get_attempts"] == 2 and initial["pages_requested"] == 1
    if scenario in {"restart", "second_mutation", "shared_budget", "no_replacement_pages", "failed_replacement"}:
        assert initial["first_mutation"] == {
            "offset": 10, "invariant": "reported_total_changed", "previous_total": 70, "observed_total": 69,
        }
        assert initial["first_page_total"] == 70 and initial["last_observed_total"] == 69
        assert initial["positions_walked"] == 20
        assert initial["terminal_detail"] == "collection_mutation_detected"
        assert replacement["mutated"] == (scenario == "second_mutation")
    if scenario == "restart":
        assert receipt["inventory_items"] == 3
        assert replacement["first_page_total"] == replacement["positions_walked"] == 3
        assert receipt["enumeration_complete"] and receipt["absence_authority"]
    if scenario == "second_mutation":
        assert replacement["terminal_detail"] == "pagination_ended_before_reported_total"
        assert receipt["enumeration_complete"] is False and not receipt["absence_authority"]
    if scenario == "overlap":
        assert initial["first_mutation"] == {
            "offset": 10, "invariant": "overlapping_stable_ids", "previous_total": None, "observed_total": None,
        }
        assert initial["overlapping_ids"] == 1 and receipt["restarted"]
    anomalies = {
        "duplicate": ("duplicate_stable_ids", 0, 1),
        "repeated": ("repeated_page", 10, 10),
        "repeated_drift": ("repeated_page", 10, 10),
        "mutation_with_duplicate": ("duplicate_stable_ids", 10, 1),
    }
    if scenario in anomalies:
        kind, offset, count = anomalies[scenario]
        assert initial["page_anomaly"] == {"kind": kind, "offset": offset, "count": count}
        assert initial["mutated"] == (scenario in {"repeated_drift", "mutation_with_duplicate"})
        assert initial["positions_walked"] == {
            "duplicate": 2, "repeated": 20, "repeated_drift": 20, "mutation_with_duplicate": 12,
        }[scenario]
    if scenario == "mutation_with_duplicate":
        assert not receipt["restarted"] and receipt["coverage"] == "failed"
    if scenario in {"budget_cap", "shared_budget", "no_replacement_pages"}:
        final = replacement or initial
        assert final["stop_reason"] in {"maximum_pages_reached", "maximum_results_reached"}
        assert receipt["enumeration_complete"] is False and not receipt["absence_authority"]
    if scenario == "no_replacement_pages":
        assert replacement["pages_requested"] == 0 and replacement["first_page_total"] is None
        assert replacement["positions_walked"] is None
    if scenario == "failed_replacement":
        assert replacement["get_attempts"] == 1 and replacement["positions_walked"] is None
        assert replacement["interrupted_stage"] == "request" and receipt["inventory_items"] == 0
        assert receipt["enumeration_complete"] is None
    if scenario == "missing_total":
        assert initial["first_page_total"] is None and initial["positions_walked"] is None
        assert initial["interrupted_stage"] == "response_validation"
        assert receipt["enumeration_complete"] is None
    if scenario == "bad_record":
        assert initial["positions_walked"] == 1 and initial["normalized_jobs"] == 0
        assert initial["interrupted_stage"] == "normalization"
        assert receipt["enumeration_complete"] is False
    if scenario == "short":
        assert receipt["stop_reason"] == "short_page_before_reported_total"
        assert initial["positions_walked"] < initial["first_page_total"]

    renderer = _PublicReportRenderer([receipt], 0, wrapper_runtime_seconds=0.0)
    renderer._print_event(receipt)
    public = report_path.read_text() + capsys.readouterr().out
    assert "Eightfold terminal" in public
    for private in ("SECRET", "https://", "REQ-", "positionUrl", "organization_id"):
        assert private not in public


def test_complete_discovery_enumeration_carries_no_absence_authority(employers, tmp_path):
    _, receipt = exercise(employers["Microsoft"], "one_page", tmp_path / "events.jsonl")
    assert receipt["enumeration_complete"] and not receipt["absence_authority"]
    assert receipt["coverage"] == "incomplete"
    assert validate_public_event(receipt) == receipt
    assert read_public_event_line((json.dumps(receipt) + "\n").encode()) == receipt


@pytest.mark.parametrize("name", LEGACY_EXAMPLES)
def test_previously_supplied_receipt_is_still_valid(name):
    receipt = LEGACY_EXAMPLES[name]
    assert validate_public_event(receipt) == receipt
    assert read_public_event_line((json.dumps(receipt) + "\n").encode()) == receipt


def test_false_completion_claim_against_bounded_replacement(employers, tmp_path):
    _, current = exercise(employers[EMPLOYERS[0]], "shared_budget", tmp_path / "report")
    for receipt in (current, LEGACY_EXAMPLES["mutation_then_bounded_replacement"]):
        assert receipt["replacement"]["last_observed_total"] == 20
        assert receipt["replacement"]["positions_walked"] == 10
        assert receipt["replacement"]["stop_reason"] == "maximum_pages_reached"
        event = {**receipt, "enumeration_complete": True, "coverage": "complete", "absence_authority": True}
        assert validate_public_event(event) is None
        assert read_public_event_line((json.dumps(event) + "\n").encode()) is None


@pytest.mark.parametrize(("side", "field", "value"), [
    ("", "enumeration_complete", False),
    ("", "enumeration_complete", None),
    ("", "coverage", "incomplete"),
    ("", "stop_reason", "collection_changed_during_scan"),
    ("", "stop_reason", "validated_zero_jobs"),
    ("", "inventory_items", 2),
    ("", "jobs_collected", 2),
    ("", "jobs_retained", 4),
    ("replacement", "stop_reason", "maximum_pages_reached"),
    ("replacement", "stop_reason", "reported_total_reached"),
    ("replacement", "normalized_jobs", 2),
    ("replacement", "first_page_total", 4),
    ("replacement", "last_observed_total", 2),
    ("replacement", "terminal_detail", "maximum_results_reached"),
    ("replacement", "terminal_detail", "collection_mutation_detected"),
    ("replacement", "interrupted_stage", "normalization"),
])
def test_cross_field_mutations_rejected(employers, tmp_path, side, field, value):
    _, receipt = exercise(employers[EMPLOYERS[0]], "restart", tmp_path / "report")
    (receipt[side] if side else receipt)[field] = value
    assert validate_public_event(receipt) is None
    assert read_public_event_line((json.dumps(receipt) + "\n").encode()) is None


@pytest.mark.parametrize(("scenario", "side", "projected", "first", "second", "constrained"), [
    ("one_page", "initial", 1, "unnecessary", "unnecessary", False),
    ("expanded", "initial", 14, "adaptive_page_allowance", "granted", False),
    ("overlap", "initial", 3, "granted", "eligible_first_stage_granted", False),
    ("restart", "initial", 7, "granted", "collection_changed", False),
    ("restart", "replacement", 1, "unnecessary", "unnecessary", False),
    ("budget_cap", "initial", 1001, "absolute_page_ceiling", "absolute_page_ceiling", False),
    ("shared_budget", "replacement", 2, "unnecessary", "unnecessary", True),
    ("no_replacement_pages", "replacement", None, "not_reached", "not_reached", True),
    ("failed_replacement", "replacement", None, "not_reached", "not_reached", False),
])
def test_expansion_outcomes(employers, tmp_path, scenario, side, projected, first, second, constrained):
    _, receipt = exercise(employers[EMPLOYERS[0]], scenario, tmp_path / "report")
    assert receipt[side]["expansion"] == {
        "projected_pages": projected, "first_stage": first, "listing_only": second,
        "shared_pages_constrained": constrained,
    }
    for key, value in (
        ("projected_pages", True), ("first_stage", "SECRET"), ("listing_only", "granted" if second != "granted" else "unnecessary"),
        ("shared_pages_constrained", not constrained),
    ):
        event = deepcopy(receipt)
        event[side]["expansion"][key] = value
        assert validate_public_event(event) is None
        assert read_public_event_line((json.dumps(event) + "\n").encode()) is None


def test_missing_expansion_observations_remain_null(employers, tmp_path):
    _, receipt = exercise(employers[EMPLOYERS[0]], "expanded", tmp_path / "report")
    for key in ("first_stage", "listing_only", "projected_pages"):
        receipt["initial"]["expansion"][key] = None
    assert validate_public_event(receipt) == receipt


def test_absolute_job_ceiling_precedes_absolute_page_ceiling(employers, tmp_path):
    with patch.dict(CASES, {"job_ceiling": [_page(20001, P1), _page(20001, P2)]}):
        _, receipt = exercise(employers[EMPLOYERS[0]], "job_ceiling", tmp_path / "report")
    assert receipt["initial"]["expansion"]["first_stage"] == "absolute_job_ceiling"
    assert receipt["initial"]["expansion"]["listing_only"] == "absolute_job_ceiling"


def test_replacement_reconsiders_second_stage_after_initial_mutation(employers, tmp_path):
    replacement = [_page(133, range(start, min(start + 10, 134))) for start in range(1, 134, 10)]
    pages = [_page(133, P1), _page(132, P2), *replacement]
    with patch.dict(CASES, {"second_stage_restart": pages}):
        _, receipt = exercise(employers[EMPLOYERS[0]], "second_stage_restart", tmp_path / "report")
    assert receipt["initial"]["expansion"]["first_stage"] == "adaptive_page_allowance"
    assert receipt["initial"]["expansion"]["listing_only"] == "collection_changed"
    assert receipt["initial"]["budget"]["effective_pages"] == 2
    assert receipt["replacement"]["expansion"]["listing_only"] == "granted"
    assert receipt["replacement"]["budget"]["effective_pages"] == 14
    assert receipt["enumeration_complete"] is True


def test_shared_budget_can_constrain_a_granted_expansion(employers, tmp_path):
    pages = [_page(70, P1), _page(69, P2), _page(133, P1)]
    with patch.dict(CASES, {"shared_budget": pages}):
        _, receipt = exercise(employers[EMPLOYERS[0]], "shared_budget", tmp_path / "report")
    assert receipt["replacement"]["expansion"] == {
        "projected_pages": 14, "first_stage": "adaptive_page_allowance",
        "listing_only": "granted", "shared_pages_constrained": True,
    }
    assert receipt["enumeration_complete"] is False


def test_terminal_accounting_uses_normalized_inventory(employers, tmp_path):
    # PCSx can reach its normalized total after walking extra raw positions.
    with patch.dict(CASES, {"extra_positions": [_page(2, P1[:3])]}):
        _, receipt = exercise(employers[EMPLOYERS[0]], "extra_positions", tmp_path / "report")
    # All three records fit within the normal job budget, so this fixture is
    # explicitly incomplete. A second fixture stops normalization at its limit.
    assert receipt["enumeration_complete"] is False
    pages = [_page(21, P1), _page(21, P2), _page(21, range(21, 24))]
    with patch.dict(CASES, {"extra_positions": pages}):
        _, receipt = exercise(employers[EMPLOYERS[0]], "extra_positions", tmp_path / "larger")
    assert receipt["initial"]["positions_walked"] == 23
    assert receipt["inventory_items"] == 21 and receipt["enumeration_complete"] is True
    assert validate_public_event(receipt) == receipt


def test_expired_source_health_does_not_change_budget_decisions(employers, tmp_path):
    target = employers[EMPLOYERS[0]]
    normal, receipt = exercise(target, "expanded", tmp_path / "normal")
    previous = {source_health_key(target): {
        "cooldown_until": "2026-12-06T00:00:00Z", "consecutive_transient_failures": 5,
        "last_failure_classification": "non_transient",
    }}
    recovered, recovered_receipt = exercise(target, "expanded", tmp_path / "expired", previous=previous)
    assert recovered_receipt == receipt
    for key in ("sends", "sleeps", "adapter_results", "inventory", "coverage"):
        assert recovered[key] == normal[key]


@pytest.mark.parametrize("scenario", ["one_page", "missing_total", "restart", "failed_replacement"])
@pytest.mark.parametrize("observer", ["_terminal_traversal", "enumeration_completed"])
def test_receipt_fault_preserves_scanner_behavior(employers, tmp_path, scenario, observer):
    target = employers[EMPLOYERS[0]]
    normal, receipt = exercise(target, scenario, tmp_path / "normal")
    assert receipt is not None
    if observer == "_terminal_traversal":
        owner = eightfold
        build = eightfold._terminal_traversal

        def fail_on_final(metadata, remaining):
            if metadata.get("total_count_changed"):
                return build(metadata, remaining)
            raise KeyError("injected traversal fault")

        fault = patch.object(owner, observer, side_effect=fail_on_final)
    else:
        fault = patch(
            "src.scraper.company_careers.scanner.enumeration_completed",
            side_effect=ValueError("injected enumeration fault"),
        )
    with fault as injected:
        faulty, receipt = exercise(target, scenario, tmp_path / "fault")
    assert injected.called
    assert faulty == normal and receipt is None


@pytest.mark.parametrize("error", [AdapterError("original adapter failure"), requests.Timeout("original timeout")])
def test_finally_fault_preserves_original_exception_instance(employers, error):
    target = employers[EMPLOYERS[0]]
    with requests.Session() as session, (
        patch.object(eightfold, "_get_page", side_effect=error)
    ), patch.object(eightfold, "_terminal_traversal", side_effect=KeyError("observer failed")):
        with pytest.raises(type(error)) as raised:
            eightfold.fetch_jobs(session, target)
    assert raised.value is error
    assert "eightfold_terminal" not in adapter_exception_metadata(error)


def test_malformed_eightfold_receipts_are_rejected_in_both_validators(employers, tmp_path):
    _, receipt = exercise(employers[EMPLOYERS[0]], "restart", tmp_path / "events.jsonl")
    corrupt = (
        ("initial", "first_page_total", True),
        ("initial", "first_page_total", 200_000_000),
        ("initial", "first_mutation", {"offset": 100, "invariant": "overlapping_stable_ids"}),
        ("initial", "terminal_detail", "::warning::SECRET"),
        ("initial", "job_ids", ["SECRET"]),
        ("replacement", "budget", []),
        ("replacement", "positions_walked", 1000),
        ("replacement", "page_anomaly", {"kind": "https://provider.test", "offset": 0, "count": 1}),
    )
    for side, field, value in corrupt:
        event = deepcopy(receipt)
        event[side][field] = value
        assert validate_public_event(event) is None
        assert read_public_event_line((json.dumps(event) + "\n").encode()) is None
    for field, value in (
        ("name", "https://user:secret@example.test"), ("restarted", 1),
        ("coverage", []), ("inventory_items", "0"), ("stop_reason", "SECRET"),
    ):
        assert validate_public_event({**receipt, field: value}) is None
    assert read_public_event_line((json.dumps(receipt) + " " * 4096 + "\n").encode()) is None


def test_eightfold_reversal_is_exact_and_sealed(tmp_path):
    from scripts import validate_closeout_recovery as proof

    record = proof.recovery_revision(proof.EIGHTFOLD_REVISION, proof.EIGHTFOLD_REVISION_SHA256)
    diagnostics = proof.recovery_revision(
        proof.FAILURE_DIAGNOSTICS_REVISION, proof.FAILURE_DIAGNOSTICS_REVISION_SHA256
    )
    cost_planner = proof.recovery_revision(proof.WORKDAY_COST_REVISION, proof.WORKDAY_COST_REVISION_SHA256)
    for path, change in record.items():
        current = (proof.ROOT / path).read_bytes()
        eightfold = proof.restore_runtime_revision(path, current, cost_planner)
        eightfold = proof.restore_runtime_revision(path, eightfold, diagnostics)
        assert proof.digest(eightfold) == change["patched_sha256"]
        predecessor = proof.restore_runtime_revision(path, eightfold, record)
        assert proof.digest(predecessor) == change["original_sha256"]
        if path in {"scripts/public_ci_report.py", "src/scraper/company_careers/scanner.py"}:
            assert proof.digest(predecessor) == proof.recovery_revision(
                proof.D1_REVISION, proof.D1_REVISION_SHA256
            )[path]["patched_sha256"]
        assert proof.before_recovery_revision(path, current) == proof.before_recovery_revision(path, predecessor)
        duplicate = tmp_path / path
        duplicate.parent.mkdir(parents=True, exist_ok=True)
        duplicate.write_bytes(current)
    proof.validate_eightfold_revision(tmp_path)
    duplicate.write_bytes(current + b"\n")
    with pytest.raises(ValueError, match="Unexpected Eightfold terminal runtime"):
        proof.validate_eightfold_revision(tmp_path)
    changed_record = tmp_path / "runtime-reversal.json"
    changed_record.write_bytes(proof.EIGHTFOLD_REVISION.read_bytes() + b"\n")
    with pytest.raises(ValueError, match="reversal record changed"):
        proof.recovery_revision(changed_record, proof.EIGHTFOLD_REVISION_SHA256)


if __name__ == "__main__":
    # Running this file with each checkout on PYTHONPATH compares behavior
    # without requiring the receipt feature on the two historical revisions.
    compare = {}
    receipts = {}
    targets = employers.__wrapped__()
    with TemporaryDirectory() as temp:
        for employer, target in targets.items():
            for scenario in CASES:
                key = f"{employer} / {scenario}"
                compare[key], receipts[key] = exercise(target, scenario, Path(temp) / f"{len(compare)}.jsonl")
    print(json.dumps(receipts if "--receipts" in sys.argv else compare, sort_keys=True))
