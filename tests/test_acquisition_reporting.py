"""Acquisition-stage reporting through the real scheduled scanner."""

from datetime import timedelta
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
from src.scraper.company_careers.models import (
    AdapterError, AdapterResult, CompanyTarget, CoverageStatus, SourceScanMetadata,
)
from src.scraper.company_careers.source_cooldown import source_health_key
from src.scraper.company_careers.workday_admission import WorkdayAdmissionProfile
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry
from src.scraper.company_careers.workday_throttle import WorkdayThrottle
from tests.a2_acquisition_fixture import fixture_scan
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
    unmetered = make_scanner([target], telemetry=telemetry).scan()
    unknown = telemetry.acquisition_summary(finished=True)
    assert not unmetered.results[0].authoritative_for_absence
    assert unknown["workday_listing_posts"] is None
    assert unknown["workday"]["adapter_invoked"] == unknown["workday"]["enumeration_unavailable"] == 1
    assert unknown["workday"]["enumeration_completed"] is None
    assert unknown["workday"]["enumeration_confirmed"] == 0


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
    report = make_scanner(targets, telemetry=telemetry, workday_lane=lane).scan()
    outcome = telemetry.acquisition_summary(finished=True)
    assert [result.stop_reason for result in report.results] == ["workday_lane_worker_exit"] * 2
    assert outcome["workday"]["configured"] == outcome["workday"]["represented"] == 2
    assert outcome["workday"]["authoritative_complete"] == 0
    assert outcome["workday"]["other_internal_deferral"] == 2
    assert outcome["workday"]["adapter_invoked"] is None
    assert outcome["workday_listing_posts"] is None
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
        jobs=[], scan=SourceScanMetadata(authoritative_total_present=True, total_available=0),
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
