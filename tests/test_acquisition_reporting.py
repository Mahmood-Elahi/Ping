"""Acquisition-stage reporting through the real scheduled scanner."""

from collections import Counter
from datetime import timedelta
from hashlib import sha256
import json
from pathlib import Path
import subprocess
import sys
from urllib.parse import urlsplit

import pytest
import requests

from scripts import run_public_ci_step, update_student_dashboard
from scripts.public_ci_report import PublicCIReporter, validate_public_event
from src.scraper.company_careers import scanner, workday_lane
from src.scraper.company_careers.acquisition_reporting import AcquisitionObservations
from src.scraper.company_careers.adapters import workday
from src.scraper.company_careers.models import (
    AdapterError, AdapterResult, CompanyTarget, CoverageStatus, InventoryAuthority, SourceScanMetadata,
)
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.source_cooldown import reconcile_source_health, source_health_key
from src.scraper.company_careers.student_roles import configure_student_targets
from src.scraper.company_careers.workday_admission import (
    WorkdayAdmissionProfile, has_authoritative_workday_binding,
)
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry
from src.scraper.company_careers.workday_throttle import WorkdayThrottle
from tests.a2_acquisition_fixture import capture, fixture_scan, serialize
from tests.test_phase4_workday_protocol import item
from tests.test_update_student_dashboard import FakeStore
from tests.test_workday_telemetry import AS_OF, fake_response, workday_target


def test_terminal_representation_does_not_count_as_acquisition(monkeypatch):
    events = []
    scan, report, _ = fixture_scan(monkeypatch, lambda kind, **fields: events.append((kind, fields)))
    assert len(scan.targets) == len(report.results) == 9
    telemetry = scan.workday_telemetry
    assert hasattr(telemetry, "acquisition_summary"), (
        "The public attempted count represents all 9 terminal results, including overflow and "
        "cooldown, and the reporter has no acquisition stages for the 7 adapter invocations."
    )
    summary = telemetry.acquisition_summary(finished=True)
    assert summary["all_sources"]["represented"] == 9
    assert summary["all_sources"]["selected"] == 8
    assert summary["all_sources"]["adapter_invoked"] == 7
    assert summary["workday_listing_posts"]["sources"] == 5
    assert summary["workday_listing_posts"]["requests"] == 6
    counts = summary["all_sources"]
    assert counts["enumeration_completed"] is None
    assert counts["enumeration_confirmed"] == 2
    assert counts["authoritative_complete"] == 1
    assert counts["internally_deferred"] == 4
    assert counts["recovery_overflow"] == counts["stored_cooldown"] == 1
    assert counts["provider_hold"] == counts["request_admission_backpressure"] == 1
    assert counts["provider_failure"] == 3
    assert counts["http_response"] == 5
    assert summary["workday_listing_posts"]["http_429"] == 2
    assert summary["workday_listing_posts"]["provider_failures"] == 3
    assert all(result.target is target for result, target in zip(report.results, scan.targets))


def make_scanner(targets, *, telemetry, **kwargs):
    return scanner.CompanyCareersScanner(
        targets=targets, as_of=AS_OF, parent_source_mappings=[], max_workers=1,
        workday_telemetry=telemetry, **kwargs,
    )


def test_workday_recovery_identity_gate_defaults_off(monkeypatch):
    monkeypatch.delenv("PING_WORKDAY_RECOVERY_IDENTITY_GATE", raising=False)
    args = update_student_dashboard.parse_args(["--skip-sheets"])
    assert not scanner.CompanyCareersScanner(targets=[]).workday_recovery_identity_gate
    assert not update_student_dashboard.build_pipeline(
        args, [], None,
    ).company_careers_scanner.workday_recovery_identity_gate
    monkeypatch.setenv("PING_WORKDAY_RECOVERY_IDENTITY_GATE", "true")
    assert update_student_dashboard.build_pipeline(
        args, [], None,
    ).company_careers_scanner.workday_recovery_identity_gate
    args.audit = True
    assert not update_student_dashboard.build_pipeline(
        args, [], None,
    ).company_careers_scanner.workday_recovery_identity_gate


def test_workday_recovery_gate_off_preserves_a2_payloads(monkeypatch):
    health, operations = capture(monkeypatch)
    assert sha256(health).hexdigest() == "13f7b89ff4259741dd38795278778fe9d9afe33d7e73d3a11d41e63884135351"
    assert sha256(operations).hexdigest() == "e9116b39b777009a8dc2340c4774814aaa9679e0dbad040794f9e9e05babf5e3"


def structural_workday_authority(targets, monkeypatch):
    def empty_listing(_adapter, request, **_options):
        assert request.method == "POST" and urlsplit(request.url).path.startswith("/wday/cxs/")
        response = fake_response(request, 200)
        facets = [
            {"facetParameter": key, "values": [{"id": value, "count": 0} for value in values]}
            for key, values in json.loads(request.body).get("appliedFacets", {}).items()
        ]
        response._content = json.dumps({"total": 0, "jobPostings": [], "facets": facets}).encode()
        return response

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", empty_listing)
    # Supply complete, empty inventory so the production adapter and finalizer
    # expose structural authority independently of any live provider outcome.
    report = make_scanner(targets, telemetry=None).scan()
    return [result.authoritative_for_absence for result in report.results]


def test_workday_identity_predicate_matches_authority_for_effective_roster(monkeypatch):
    targets = [
        target for target in configure_student_targets(load_target_companies(apply_reliability_repairs=True))
        if target.platform == "workday"
    ]
    actual = structural_workday_authority(targets, monkeypatch)
    assert Counter(actual) == {True: 59, False: 49}
    mismatches = [
        target.name for target, authoritative in zip(targets, actual, strict=True)
        if has_authoritative_workday_binding(target) != authoritative
    ]
    assert mismatches == []


@pytest.mark.parametrize("field, value", [
    ("workday_identity", {}),
    ("expected_employer_name", "Different employer"),
    ("expected_source_scope", "other"),
    ("expected_workday_tenant", "other"),
    ("expected_workday_site", "Other"),
    ("expected_workday_hostname", "other.wd1.myworkdayjobs.com"),
    ("allowed_apply_hosts", []),
    ("official_source_url", "http://fixture.example/careers"),
    ("official_binding_target_url", "https://fixture.example/Other"),
    ("wd_subdomain", "wd12345"),
    ("source_activation", "inactive"),
    ("inventory_authority", InventoryAuthority.DISCOVERY_ONLY),
])
def test_invalid_workday_bindings_cannot_authorize_inventory(field, value, monkeypatch):
    valid, invalid = workday_target("exact"), workday_target("invalid")
    if field in invalid.workday_identity:
        invalid.workday_identity[field] = value
    else:
        setattr(invalid, field, value)
    assert structural_workday_authority([valid, invalid], monkeypatch) == [True, False]
    assert has_authoritative_workday_binding(valid)
    assert not has_authoritative_workday_binding(invalid)


def test_workday_identity_gate_filters_before_cap_and_reconciles_every_source(monkeypatch, tmp_path):
    blocked = [workday_target(name) for name in
               ("missing", "wrong-site", "wrong-host", "discovery", "inactive", "bad-route")]
    blocked[0].workday_identity = {}
    blocked[1].workday_identity["expected_workday_site"] = "Unconfigured"
    blocked[2].allowed_apply_hosts = []
    blocked[3].inventory_authority = InventoryAuthority.DISCOVERY_ONLY
    blocked[4].source_activation = "inactive"
    blocked[5].wd_subdomain = "wd12345"
    bad_route_host = "bad-route.wd12345.myworkdayjobs.com"
    blocked[5].allowed_apply_hosts = [bad_route_host]
    blocked[5].workday_identity.update(
        expected_workday_hostname=bad_route_host, expected_apply_hostname=bad_route_host,
        official_binding_target_url=f"https://{bad_route_host}/External",
    )
    eligible = [workday_target(f"recovery-{index}") for index in range(20)]
    healthy, cooled, ordinary = [workday_target(name) for name in ("healthy", "cooled", "ordinary")]
    cooled.workday_identity = ordinary.workday_identity = {}
    targets = [*blocked, *eligible, ordinary, cooled, healthy]
    expired = (AS_OF - timedelta(hours=1)).isoformat()
    states = {source_health_key(target): {"cooldown_until": expired} for target in blocked + eligible}
    # The earliest recovery candidate is last in registry order. The other
    # candidates tie, so their relative registry order must remain stable.
    states[source_health_key(eligible[-1])]["updated_at"] = (AS_OF - timedelta(days=1)).isoformat()
    states[source_health_key(healthy)] = {"last_successful_authoritative_inventory": expired}
    states[source_health_key(cooled)] = {"cooldown_until": (AS_OF + timedelta(hours=1)).isoformat()}

    dispatched, invoked, observed = [], [], []

    def dispatch(_adapter, request, **_kw):
        dispatched.append(urlsplit(request.url).hostname.split(".")[0])
        response = fake_response(request, 200)
        response._content = json.dumps({"total": 1, "jobPostings": [item(0)], "facets": []}).encode()
        return response

    def adapter(session, target, timeout):
        invoked.append(target.name)
        return workday.fetch_jobs(session, target, timeout)

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    monkeypatch.setitem(scanner.ADAPTERS, "workday", adapter)
    tick = [0.0]
    throttle = WorkdayThrottle(
        clock=lambda: tick[0], sleep=lambda delay: tick.__setitem__(0, tick[0] + delay),
        wall_clock=lambda: AS_OF.timestamp() + tick[0],
    )
    path = tmp_path / "report.jsonl"
    path.touch()
    reporter = PublicCIReporter(path)
    telemetry = WorkdayTelemetry(reporter.emit)
    current = make_scanner(
        targets, telemetry=telemetry, cooldown_states=states, session_factory=throttle.session,
        result_observer=lambda result: (observed.append(result), reporter.company_result(result)),
        workday_recovery_identity_gate=True,
    )
    report = current.scan()
    admitted = [eligible[-1], *eligible[:15]]
    assert len(admitted) == scanner.WORKDAY_RECOVERY_SOURCES_PER_SCAN == 16
    assert invoked == dispatched == [target.name for target in [healthy, *admitted, ordinary]]
    assert len(observed) == len(report.results) == len(targets)
    assert [result.target for result in report.results] == targets
    assert len({id(result.target) for result in observed}) == len(targets)
    by_target = {result.target.name: result for result in report.results}
    for target in blocked:
        result = by_target[target.name]
        assert result.status == CoverageStatus.COOLDOWN_SKIPPED
        assert result.stop_reason == "workday_recovery_identity_unavailable"
        assert not result.normalized_jobs and not result.authoritative_for_absence
    assert by_target[cooled.name].stop_reason == "cooldown_active"
    assert all(by_target[target.name].stop_reason == "workday_recovery_deferred" for target in eligible[15:19])
    rows = reconcile_source_health(report.results, states, as_of=AS_OF)
    assert {row["company"] for row in rows} == set(invoked)
    assert {r.target.name for r in report.results if r.authoritative_for_absence} == set(invoked) - {"ordinary"}

    summary = telemetry.acquisition_summary(finished=True)
    recovery = {"identity_unavailable": 6, "identity_eligible": 20, "admitted": 16,
                "overflow": 4, "admitted_contacted": 16}
    assert summary["acquisition_version"] == 2 and summary["workday_recovery"] == recovery
    assert summary["workday"]["represented"] == len(targets)
    assert summary["workday"]["internally_deferred"] == 11
    assert reporter.emit("acquisition_summary", **summary)
    events, rejected = run_public_ci_step._read_public_events(path)
    assert rejected == 0
    queues = {
        e["source"]: e for e in events if e["type"] == "workday_queue"
    }
    exclusions = {
        e["source"]: e["name"] for e in events if e["type"] == "workday_identity_exclusion"
    }
    terminals = [e for e in events if e["type"] == "workday_result"]
    posts = [e for e in events if e["type"] == "workday_post"]
    roster = {i: target.name for i, target in enumerate(targets, 1)}
    assert exclusions == {i: target.name for i, target in enumerate(blocked, 1)}
    assert queues.keys().isdisjoint(exclusions)
    assert {source: e["name"] for source, e in queues.items()} | exclusions == roster
    assert Counter(e["source"] for e in terminals) == dict.fromkeys(roster, 1)
    assert {
        e["source"] for e in terminals
        if e["outcome"] == "skipped" and e["reason"] == "workday_recovery_identity_unavailable"
    } == exclusions.keys()
    assert [roster[e["source"]] for e in posts] == dispatched
    assert all(e["source"] not in exclusions for e in posts)
    assert Counter(e["queue"] for e in queues.values()) == {"staged": 19, "recovery_overflow": 4}
    assert sum(e["type"] == "workday_queue" for e in events) == len(queues)
    renderer = run_public_ci_step._PublicReportRenderer(events, rejected, wrapper_runtime_seconds=1)
    assert renderer.workday_terminal_accounting and renderer.workday_posts_available
    job_summary = tmp_path / "summary.md"
    renderer.append_job_summary(str(job_summary), return_code=0)
    assert "Workday recovery identity gate (identity_unavailable=6" in job_summary.read_text()
    event = {"v": 1, "type": "acquisition_summary", **summary}
    assert validate_public_event({**event, "acquisition_version": 1}) is None
    assert validate_public_event({**event, "workday_recovery": {**recovery, "admitted": 17}}) is None
    assert validate_public_event({**event, "workday_listing_posts": None}) is None
    assert validate_public_event({
        **event, "workday_listing_posts": None,
        "workday_recovery": {**recovery, "admitted_contacted": None},
    })


def test_gate_receipts_distinguish_zero_contacts_from_missing_observations(monkeypatch, capsys):
    excluded = workday_target("excluded")
    excluded.workday_identity = {}
    events = []

    def emit(kind, **fields):
        event = validate_public_event({"v": 1, "type": kind, **fields})
        assert event is not None
        events.append(event)

    telemetry = WorkdayTelemetry(emit)
    expired = (AS_OF - timedelta(hours=1)).isoformat()
    make_scanner(
        [excluded], telemetry=telemetry, cooldown_states={source_health_key(excluded): {"cooldown_until": expired}},
        workday_recovery_identity_gate=True,
    ).scan()
    emit("acquisition_summary", **telemetry.acquisition_summary(finished=True))
    for records, expected in ((events, 0), (events[:-1], None)):
        renderer = run_public_ci_step._PublicReportRenderer(records, 0, wrapper_runtime_seconds=1)
        assert renderer.workday_terminal_accounting is (expected == 0)
        renderer.print_log()
        receipts = [
            json.loads(line.removeprefix("Ping report: Workday telemetry "))
            for line in capsys.readouterr().out.splitlines()
            if line.startswith("Ping report: Workday telemetry {")
        ]
        terminal, = (e for e in receipts if e["type"] == "workday_result")
        assert terminal["physical_posts"] == expected


def test_identity_exclusion_never_falls_through_to_shared_queue(monkeypatch):
    target = workday_target("missing")
    target.workday_identity = {}
    monkeypatch.setitem(scanner.ADAPTERS, "workday", broken_telemetry)
    telemetry = WorkdayTelemetry(lambda *_args, **_fields: True)
    expired = (AS_OF - timedelta(hours=1)).isoformat()
    current = make_scanner(
        [target], telemetry=telemetry, cooldown_states={source_health_key(target): {"cooldown_until": expired}},
        workday_recovery_identity_gate=True,
    )
    report = current.scan()
    assert len(report.results) == 1
    assert report.results[0].stop_reason == "workday_recovery_identity_unavailable"
    summary = telemetry.acquisition_summary(finished=True)
    assert summary["workday"]["selected"] == summary["workday"]["adapter_invoked"] == 0
    assert summary["workday_listing_posts"]["requests"] == summary["workday_recovery"]["admitted_contacted"] == 0


def test_gate_preserves_genuine_provider_holds_and_health_transitions(monkeypatch):
    blocked, first, held, second, paused = [
        workday_target(name, tenant="first" if name == "held" else name)
        for name in ("invalid", "first", "held", "second", "paused")
    ]
    blocked.workday_identity["expected_employer_name"] = "Wrong employer"
    targets = [blocked, first, held, second, paused]
    expired = (AS_OF - timedelta(hours=1)).isoformat()
    states = {source_health_key(target): {
        "cooldown_until": expired, "consecutive_transient_failures": 5,
    } for target in targets}

    def run(enabled):
        tick = [0.0]
        requests_sent = []

        def dispatch(_adapter, request, **kwargs):
            requests_sent.append((request.method, request.url, request.body.decode(), dict(request.headers),
                                  kwargs["timeout"], tick[0]))
            return fake_response(request, 429, retry_after="90")

        monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
        throttle = WorkdayThrottle(
            clock=lambda: tick[0], sleep=lambda delay: tick.__setitem__(0, tick[0] + delay),
            wall_clock=lambda: AS_OF.timestamp() + tick[0],
        )
        telemetry = WorkdayTelemetry(lambda *_args, **_fields: True)
        report = make_scanner(
            targets, telemetry=telemetry, cooldown_states=states, session_factory=throttle.session,
            workday_recovery_identity_gate=enabled,
        ).scan()
        return report, reconcile_source_health(report.results, states, as_of=AS_OF), requests_sent, telemetry

    baseline, baseline_rows, baseline_posts, legacy = run(False)
    gated, gated_rows, gated_posts, evaluated = run(True)
    legacy_summary = legacy.acquisition_summary(finished=True)
    assert legacy_summary["acquisition_version"] == 1 and "workday_recovery" not in legacy_summary
    summary = evaluated.acquisition_summary(finished=True)
    assert summary["workday_recovery"]["admitted_contacted"] == 2
    assert summary["workday_listing_posts"]["http_429"] == 2
    assert summary["workday"]["provider_hold"] == summary["workday"]["request_admission_backpressure"] == 1
    assert len(baseline_posts) == 2 and serialize(gated_posts) == serialize(baseline_posts)
    assert gated.results[0].stop_reason == "workday_recovery_identity_unavailable"
    assert baseline.results[0].source_identity_status == "failed"
    assert baseline_rows[0]["company"] == blocked.name
    assert serialize(gated_rows) == serialize(baseline_rows[1:])
    assert serialize([r.to_coverage_dict() for r in gated.results[1:]]) == serialize(
        [r.to_coverage_dict() for r in baseline.results[1:]],
    )


def test_partial_traversal_and_body_transport_failure_are_distinct(monkeypatch):
    target = workday_target("partial")
    telemetry = WorkdayTelemetry(lambda *_args, **_fields: True)
    tick = [0.0]
    throttle = WorkdayThrottle(clock=lambda: tick[0], sleep=lambda delay: tick.__setitem__(0, tick[0] + delay))
    url = "https://partial.wd1.myworkdayjobs.com/wday/cxs/partial/External/jobs"
    calls = []

    class BrokenBody:
        def stream(self, *_args, **_kwargs):
            raise requests.ReadTimeout("fixture body failed")

    def dispatch(_adapter, request, **_kw):
        calls.append((request.method, request.body))
        response = fake_response(request, 200)
        if len(calls) == 3:
            response.raw = BrokenBody()
            response._content_consumed = False
            response._content = False
        return response

    def partial(session, _target, timeout):
        session.get("https://partial.wd1.myworkdayjobs.com/job/example", timeout=timeout)
        session.post(url, json={"offset": 0}, timeout=timeout)
        with pytest.raises(requests.ReadTimeout):
            session.post(url, json={"offset": 20}, timeout=timeout)
        return AdapterResult(jobs=[], scan=SourceScanMetadata(
            has_more=True, total_available=21, authoritative_total_present=True,
            pages_requested=2, pages_completed=1,
        ))

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    monkeypatch.setitem(scanner.ADAPTERS, "workday", partial)
    report = make_scanner([target], telemetry=telemetry, session_factory=throttle.session).scan()
    counts = telemetry.acquisition_summary(finished=True)
    assert [method for method, _ in calls] == ["GET", "POST", "POST"]
    assert [json.loads(body)["offset"] for method, body in calls if method == "POST"] == [0, 20]
    assert counts["workday_listing_posts"] == {
        "sources": 1, "requests": 2, "http_responses": 2, "http_429": 0,
        "provider_failures": 0, "transport_failures": 1, "unresolved": 0,
    }
    assert counts["all_sources"]["transport_failure"] == 1
    assert counts["all_sources"]["enumeration_completed"] == counts["all_sources"]["enumeration_unavailable"] == 0
    assert not report.results[0].authoritative_for_absence


def test_terminal_evidence_can_precede_an_identity_rejection(monkeypatch):
    current = CompanyTarget(name="Identity fixture", platform="greenhouse", slug="identity")
    metadata = SourceScanMetadata(
        scan_complete=True, authoritative_total_present=True, total_available=0,
        identity_required=True, source_identity_status="failed",
    )
    original = dict(metadata)
    telemetry = WorkdayTelemetry(lambda *_args, **_fields: True)
    monkeypatch.setitem(scanner.ADAPTERS, "greenhouse", lambda *_: AdapterResult(jobs=[], scan=metadata))
    report = make_scanner([current], telemetry=telemetry).scan()
    counts = telemetry.acquisition_summary(finished=True)["all_sources"]
    assert original["source_identity_status"] == report.results[0].source_identity_status == "failed"
    assert counts["enumeration_completed"] == 1
    assert counts["authoritative_complete"] == 0


def test_missing_channel_and_enum_evidence_are_distinct_from_observed_zero(monkeypatch):
    target = workday_target("zero")
    states = {source_health_key(target): {"cooldown_until": (AS_OF + timedelta(hours=1)).isoformat()}}
    telemetry = WorkdayTelemetry(lambda *_args, **_fields: True)
    cooled = make_scanner([target], telemetry=telemetry, cooldown_states=states).scan()
    zero = telemetry.acquisition_summary(finished=True)
    assert cooled.results[0].status is CoverageStatus.COOLDOWN_SKIPPED
    assert zero["workday_listing_posts"]["requests"] == 0
    assert zero["workday"]["adapter_invoked"] == zero["workday"]["enumeration_unavailable"] == 0

    monkeypatch.setitem(scanner.ADAPTERS, "workday", lambda *_: AdapterResult(jobs=[]))
    unmetered = make_scanner([target], telemetry=telemetry, workday_recovery_identity_gate=True).scan()
    unknown = telemetry.acquisition_summary(finished=True)
    assert not unmetered.results[0].authoritative_for_absence
    assert unknown["workday_listing_posts"] is None
    assert unknown["workday"]["adapter_invoked"] == unknown["workday"]["enumeration_unavailable"] == 1
    assert unknown["workday"]["enumeration_completed"] is None
    assert unknown["workday"]["enumeration_confirmed"] == 0
    assert unknown["workday_recovery"] == {
        "identity_unavailable": 0, "identity_eligible": 0, "admitted": 0,
        "overflow": 0, "admitted_contacted": None,
    }
    assert validate_public_event({"v": 1, "type": "acquisition_summary", **unknown})


def test_interrupted_dispatch_retains_observations_without_inventing_a_terminal_result(monkeypatch):
    class Interrupted(BaseException):
        pass

    seen = []
    def dispatch(_adapter, request, **_kwargs):
        seen.append(urlsplit(request.url).hostname)
        if len(seen) == 2:
            raise Interrupted()
        return fake_response(request, 200)

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    telemetry = WorkdayTelemetry(lambda *_args, **_fields: True)
    # Separate throttles let the two fixtures run without real or virtual pacing.
    current = make_scanner(
        [workday_target("complete"), workday_target("unfinished")], telemetry=telemetry,
        session_factory=lambda: WorkdayThrottle(clock=lambda: 0, sleep=lambda _: None).session(),
    )
    with pytest.raises(Interrupted):
        current.scan()
    partial = telemetry.acquisition_summary(finished=False)
    assert len(seen) == 2
    assert not partial["scan_finished"]
    assert partial["workday"]["configured"] == partial["workday"]["adapter_invoked"] == 2
    assert partial["workday"]["represented"] == partial["workday"]["authoritative_complete"] == 1
    assert partial["workday_listing_posts"]["unresolved"] == 1
    assert partial["workday_listing_posts"]["transport_failures"] == 0
    assert validate_public_event({"v": 1, "type": "acquisition_summary", **partial})


def test_interrupted_lane_accounts_for_every_terminal_board_with_explicit_missingness(monkeypatch):
    # Exercise the existing lane parent and its real terminal constructor on
    # worker exit. The fixture stops before any provider send or child launch.
    monkeypatch.setattr(workday_lane, "_deadline_messages", lambda *_args, **_kw: iter(()))
    targets = [workday_target("one"), workday_target("two")]
    telemetry = WorkdayTelemetry(lambda *_args, **_fields: True)
    lane = workday_lane.WorkdayLane(WorkdayAdmissionProfile(1.0, {}, 1))
    report = make_scanner(
        targets, telemetry=telemetry, workday_lane=lane, workday_recovery_identity_gate=True,
    ).scan()
    outcome = telemetry.acquisition_summary(finished=True)
    assert [result.stop_reason for result in report.results] == ["workday_lane_worker_exit"] * 2
    assert outcome["workday"]["configured"] == outcome["workday"]["represented"] == 2
    assert outcome["workday"]["authoritative_complete"] == 0
    assert outcome["workday"]["other_internal_deferral"] == 2
    assert outcome["workday"]["adapter_invoked"] is None
    assert outcome["workday_listing_posts"] is None
    assert outcome["acquisition_version"] == 1 and "workday_recovery" not in outcome
    assert validate_public_event({"v": 1, "type": "acquisition_summary", **outcome})


def broken_telemetry(*_args, **_kwargs):
    raise RuntimeError("private fixture diagnostic")


def test_telemetry_sink_and_collection_failures_leave_operational_results_intact(monkeypatch):
    _, baseline, expected = fixture_scan(monkeypatch, lambda *_args, **_fields: True)
    scan, sink_failed, on_sink_failure = fixture_scan(monkeypatch, broken_telemetry)
    assert scan.workday_telemetry.acquisition_summary(finished=True)["workday_listing_posts"]["requests"] == 6

    monkeypatch.setattr(AcquisitionObservations, "enumeration_result", broken_telemetry)
    scan, collector_failed, on_collector_failure = fixture_scan(monkeypatch, broken_telemetry)
    assert scan.workday_telemetry.acquisition_summary(finished=True) is None
    assert expected == on_sink_failure == on_collector_failure
    assert [r.to_coverage_dict() for r in baseline.results] == [
        r.to_coverage_dict() for r in sink_failed.results
    ] == [r.to_coverage_dict() for r in collector_failed.results]


def test_untyped_failure_does_not_become_an_observed_provider_response(monkeypatch):
    target = CompanyTarget(name="Unknown fixture", platform="greenhouse", slug="unknown")
    telemetry = WorkdayTelemetry(lambda *_args, **_fields: True)

    def no_typed_evidence(*_):
        raise AdapterError("HTTP 429 in an untyped diagnostic")

    monkeypatch.setitem(scanner.ADAPTERS, "greenhouse", no_typed_evidence)
    report = make_scanner([target], telemetry=telemetry).scan()
    summary = telemetry.acquisition_summary(finished=True)
    assert report.results[0].status is CoverageStatus.FAILED_TECHNICAL
    assert summary["all_sources"]["unknown_failure_stage"] == 1
    assert summary["all_sources"]["http_response"] == summary["all_sources"]["provider_failure"] == 0
    assert summary["workday_listing_posts"] is None


def test_public_report_imports_without_installed_dependencies():
    subprocess.run(
        [sys.executable, "-S", "-c", "import scripts.public_ci_report"],
        cwd=Path(__file__).resolve().parents[1],
        check=True,
        timeout=10,
    )


def test_additive_report_is_validated_and_old_aggregate_still_renders(monkeypatch, tmp_path, capsys):
    path = tmp_path / "report.jsonl"
    path.touch()
    reporter = PublicCIReporter(path)
    current, report, _ = fixture_scan(monkeypatch, reporter.emit)
    acquisition = current.workday_telemetry.acquisition_summary(finished=True)
    event = {"v": 1, "type": "acquisition_summary", **acquisition}
    assert validate_public_event(event)
    assert validate_public_event({**event, "acquisition_version": True}) is None
    assert validate_public_event({**event, "all_sources": {
        **event["all_sources"], "enumeration_completed": 2,
    }}) is None
    assert validate_public_event({**event, "workday_listing_posts": {
        **event["workday_listing_posts"], "provider_failures": 99,
    }}) is None
    assert validate_public_event({**event, "all_sources": {
        **event["all_sources"], "raw_endpoint": "https://private.invalid/",
    }}) is None
    assert reporter.emit("acquisition_summary", **acquisition)
    state_counts = report.source_health_summary()
    assert reporter.emit(
        "scan_summary", configured_companies=9, attempted_companies=9,
        complete_companies=state_counts["complete"], incomplete_companies=state_counts["incomplete"],
        failed_companies=state_counts["failed"], jobs_fetched=22, normalized_jobs=22, retained_jobs=22,
        coverage_health=state_counts["coverage_health"], scan_runtime_seconds=1,
    )
    events, rejected = run_public_ci_step._read_public_events(path)
    assert rejected == 0
    renderer = run_public_ci_step._PublicReportRenderer(events, rejected, wrapper_runtime_seconds=1)
    renderer.print_log()
    job_summary = tmp_path / "summary.md"
    renderer.append_job_summary(str(job_summary), return_code=0)
    log = capsys.readouterr().out
    assert "configured=9, attempted=9" in log
    assert "attempted counts represented terminal results" in log
    assert '"adapter_invoked":7' in log
    assert "Metered Workday listing POSTs (sources=5, requests=6" in job_summary.read_text()
    assert "myworkdayjobs.com" not in log


def test_rendering_failure_preserves_child_exit_code(monkeypatch, tmp_path, capsys):
    monkeypatch.setenv("RUNNER_TEMP", str(tmp_path))
    monkeypatch.setattr(run_public_ci_step._PublicReportRenderer, "print_log", broken_telemetry)
    assert run_public_ci_step.run_stage("dashboard-update", [sys.executable, "-c", "raise SystemExit(17)"]) == 17
    error = capsys.readouterr().err
    assert "Public reporting unavailable" in error
    assert "private fixture diagnostic" not in error


def test_dashboard_emits_new_summary_and_persists_authority_from_the_scanner(monkeypatch, tmp_path, capsys):
    target = CompanyTarget(name="Offline endpoint", platform="greenhouse", slug="offline")
    monkeypatch.setitem(scanner.ADAPTERS, "greenhouse", lambda *_: AdapterResult(
        jobs=[], scan=SourceScanMetadata(authoritative_total_present=True, total_available=0,
                                          source_identity_status="validated"),
    ))
    monkeypatch.setattr(update_student_dashboard, "load_target_companies", lambda **_kw: [target])
    store = FakeStore()
    monkeypatch.setattr(update_student_dashboard.SupabaseJobStore, "from_env", lambda **_kw: store)
    monkeypatch.delenv("PING_WORKDAY_ADAPTIVE_SCHEDULER", raising=False)
    path = tmp_path / "report.jsonl"
    path.touch()
    monkeypatch.setenv("PING_PUBLIC_REPORT_PATH", str(path))
    args = update_student_dashboard.parse_args(["--skip-sheets", "--no-freshness", "--as-of", AS_OF.isoformat()])
    args.candidate_profile = None
    assert update_student_dashboard.run_update(args) == 0
    assert "  Sources attempted: 1" in capsys.readouterr().out.splitlines()
    events, rejected = run_public_ci_step._read_public_events(path)
    assert rejected == 0
    legacy = next(item for item in events if item["type"] == "scan_summary")
    assert legacy["attempted_companies"] == 1
    event = next(item for item in events if item["type"] == "acquisition_summary")
    assert event["scan_finished"] and event["all_sources"]["adapter_invoked"] == 1
    assert event["all_sources"]["authoritative_complete"] == 1
    assert event["workday_listing_posts"] is None
    assert store.sync_calls[0][1]["successful_source_scopes"] == ((target.name, "default"),)
    assert len(store.source_health_writes[0]) == 1
