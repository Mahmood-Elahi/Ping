"""Exercise the legacy scanner, bounded child transport and exact slot accounting."""

from collections import Counter
from dataclasses import replace
from datetime import datetime, timedelta
import json
import socket
import time
from urllib.parse import urlsplit

import pytest
import requests

from scripts import update_student_dashboard as dashboard
from scripts.public_ci_report import PublicCIReporter, read_public_event_line
from scripts.run_public_ci_step import _PublicReportRenderer, _read_public_events
from src.scraper.company_careers import scanner, workday_resumption as d1
from src.scraper.company_careers.adapters import workday
from src.scraper.company_careers.incremental import ResultAuthority
from src.scraper.company_careers.models import AdapterResult
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.source_cooldown import reconcile_source_health, source_health_key
from src.scraper.company_careers.student_roles import configure_student_targets
from src.scraper.company_careers.workday_admission import has_authoritative_workday_binding
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry
from src.scraper.company_careers.workday_throttle import WorkdayThrottle
from tests.test_phase4_workday_protocol import item
from tests.test_workday_telemetry import AS_OF, fake_response, workday_target
from tests.workday_resumption_worker import delayed_until_deadline, deliver_then_stall, trial_worker


@pytest.fixture(autouse=True)
def no_network(monkeypatch):
    def deny(*args, **kwargs):
        pytest.fail("Network forbidden in D1 fixtures")

    monkeypatch.setattr(socket.socket, "connect", deny)
    monkeypatch.setattr(socket.socket, "connect_ex", deny)
    monkeypatch.setattr(socket, "getaddrinfo", deny)


class Clock:
    def __init__(self):
        self.now = 0.0

    def sleep(self, seconds):
        self.now += seconds

    def timing(self):
        return dict(clock=lambda: self.now, sleep=self.sleep, wall_clock=lambda: AS_OF.timestamp() + self.now)


class FakeSupervisor:
    """Use the real child and adapter with deterministic timing and transport."""

    def __init__(self, clock, *, delay=0):
        self.clock = clock
        self.delay = delay
        self.calls = 0
        self.messages = []
        self.deadline = None

    def __call__(self, target, *, deadline, request_seconds, max_dispatches, report_status, kwargs):
        self.calls += 1
        assert report_status and 1 <= max_dispatches <= d1.MAX_POSTS
        self.deadline = deadline
        self.clock.sleep(self.delay)
        self.request_seconds = request_seconds
        target(self, deadline, timing=self.clock.timing(), **kwargs)
        return iter(self.messages)

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        pass

    def send(self, message):
        self.messages.append(message)

    def recv(self):
        assert self.messages[-1][0] == "dispatch"
        return min(self.deadline, self.clock.now + self.request_seconds)


def approval(target, max_posts=2):
    return d1.ReviewedBoard(source_health_key(target), d1._listing_url(target), max_posts)


def history(targets, *, warm=3):
    return {
        source_health_key(target): dict(
            last_successful_authoritative_inventory=AS_OF.isoformat() if index < warm else None,
            cooldown_until=None if index < warm else (AS_OF - timedelta(hours=1)).isoformat(),
            updated_at=(AS_OF - timedelta(hours=2)).isoformat(),
            consecutive_transient_failures=5 if index >= warm else 0,
            last_failure_classification="transient_transport" if index >= warm else None,
        )
        for index, target in enumerate(targets)
    }


def install_transport(monkeypatch, clock, *, names, hints=(None, None), second_status=429,
                      total=21, trial_status=200, trial_hint=None, fail=False, stall=False,
                      after_first=None, trigger_on_last=False):
    calls = []
    counts = Counter()

    def dispatch(adapter, request, **kwargs):
        host = urlsplit(request.url).hostname
        offset = json.loads(request.body)["offset"]
        calls.append((host, offset, clock.now, kwargs["timeout"]))
        counts[host] += 1
        status, hint = 200, None
        if host == names[1]:
            status, hint = 429, hints[0]
        elif host == names[2]:
            status, hint = second_status, hints[1]
        elif host == names[3]:
            if trigger_on_last and offset == 20:
                status = 429
            else:
                status, hint = trial_status, trial_hint
            if fail:
                raise requests.ConnectionError("fixture failed after dispatch")
            if stall:
                clock.sleep(6)
            if after_first is not None:
                after_first(host)
        response = fake_response(request, status, retry_after=hint)
        if host == names[3]:
            response._content = json.dumps({
                "total": total,
                "jobPostings": [item(i) for i in range(offset, min(offset + 20, total))],
                "facets": [],
            }).encode()
        elif status == 200:
            response._content = b'{"total":1,"jobPostings":[' + json.dumps(item(0)).encode() + b']}'
        return response

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    return calls


def run_fixture(monkeypatch, *, targets=None, states=None, selected=None, enabled=True, b1a=True,
                cutoff=2400, delay=0, telemetry_failure=False, no_telemetry=False, max_posts=2,
                **transport):
    if targets is None:
        targets = list(map(workday_target, ("warm", "signal-a", "signal-b", "selected", "next")))
    selected = selected or targets[3]
    states = history(targets) if states is None else states
    clock = Clock()
    supervisor = FakeSupervisor(clock, delay=delay)
    monkeypatch.setattr(d1, "_deadline_messages", supervisor)
    hosts = [workday._expected_workday_host(target) for target in targets[:4]]
    calls = install_transport(monkeypatch, clock, names=hosts, **transport)
    if enabled:
        throttle = d1.ResumptionThrottle(approval(selected, max_posts), cutoff, **clock.timing())
    else:
        throttle = WorkdayThrottle(**clock.timing())

    events = []
    terminals = []
    telemetry = None if no_telemetry else WorkdayTelemetry(lambda event, **fields: events.append((event, fields)))
    if telemetry_failure:
        start = telemetry.start

        def drop_trial_receipt(source, host, reading):
            if reading() >= 60:
                raise RuntimeError("optional telemetry unavailable")
            return start(source, host, reading)

        monkeypatch.setattr(telemetry, "start", drop_trial_receipt)
    current = scanner.CompanyCareersScanner(
        targets=targets, cooldown_states=states, as_of=AS_OF, parent_source_mappings=[],
        session_factory=throttle.session, max_workers=1, workday_recovery_identity_gate=b1a,
        result_observer=lambda result: terminals.append(result.target), workday_telemetry=telemetry,
    )
    result = current._scan()
    assert len(terminals) == len(result.results) == len(targets)
    assert Counter(map(id, terminals)) == Counter(map(id, targets))
    assert all(row.target is target for row, target in zip(result.results, targets))
    summary = telemetry.acquisition_summary(finished=True) if telemetry else None
    return result, calls, supervisor, events, summary, states


def trial_receipt(events):
    receipt, = [fields for kind, fields in events if kind == d1.TRIAL_EVENT]
    line = json.dumps({"v": 1, "type": d1.TRIAL_EVENT, **receipt}) + "\n"
    assert read_public_event_line(line.encode()) is not None
    return receipt


def test_unset_flag_is_legacy_and_scope_requires_review(monkeypatch):
    target = workday_target("fixture")
    monkeypatch.setenv("GITHUB_EVENT_NAME", "schedule")
    monkeypatch.setenv("PING_WORKDAY_RECOVERY_IDENTITY_GATE", "true")
    monkeypatch.delenv("PING_WORKDAY_ADAPTIVE_SCHEDULER", raising=False)
    monkeypatch.delenv("PING_WORKDAY_POST_PAUSE_TRIAL", raising=False)
    monkeypatch.setattr(d1, "REVIEWED_BOARD", approval(target))

    events = []
    telemetry = WorkdayTelemetry(lambda event, **fields: events.append((event, fields)))

    def throttle(arguments=(), deadline=2400):
        args = dashboard.parse_args(["--skip-sheets", *arguments])
        return dashboard.build_pipeline(args, [target], None, dashboard_deadline=deadline, workday_telemetry=telemetry
                                        ).company_careers_scanner._session_factory.__self__

    assert type(throttle()) is WorkdayThrottle
    assert events == []
    monkeypatch.setenv("PING_WORKDAY_POST_PAUSE_TRIAL", "true")
    assert type(throttle()) is d1.ResumptionThrottle
    assert type(throttle(deadline=None)) is WorkdayThrottle
    for args in [("--audit",), ("--dry-run",), ("--as-of", AS_OF.isoformat())]:
        assert type(throttle(args)) is WorkdayThrottle
    monkeypatch.setenv("GITHUB_EVENT_NAME", "workflow_dispatch")
    assert type(throttle()) is WorkdayThrottle
    monkeypatch.setenv("GITHUB_EVENT_NAME", "schedule")
    monkeypatch.setenv("PING_WORKDAY_ADAPTIVE_SCHEDULER", "true")
    assert type(throttle()) is WorkdayThrottle
    monkeypatch.delenv("PING_WORKDAY_ADAPTIVE_SCHEDULER")
    monkeypatch.delenv("PING_WORKDAY_RECOVERY_IDENTITY_GATE")
    assert type(throttle()) is WorkdayThrottle
    monkeypatch.setenv("PING_WORKDAY_RECOVERY_IDENTITY_GATE", "true")
    monkeypatch.setattr(d1, "REVIEWED_BOARD", None)
    assert type(throttle()) is WorkdayThrottle
    assert len(events) == 8
    assert all(event == d1.TRIAL_EVENT and not fields["evaluated"]
               and fields["stopping_reason"] == "not_evaluated" for event, fields in events)


def test_disabled_scan_preserves_b1a_reports_and_legacy_send_order(monkeypatch):
    targets = list(map(workday_target, ("warm", "signal-a", "signal-b", "selected", "next")))
    targets[-1].workday_identity = {}
    reference = run_fixture(monkeypatch, targets=targets, enabled=False)
    # A matching approval cannot change other boards or the legacy reporting.
    no_trial = run_fixture(monkeypatch, targets=targets, selected=workday_target("unreviewed"))
    reports = [[row.to_coverage_dict() for row in run[0].results] for run in (reference, no_trial)]
    assert reports[0] == reports[1]
    assert reference[1] == no_trial[1]
    assert reference[3] == [entry for entry in no_trial[3] if entry[0] != d1.TRIAL_EVENT]
    assert reference[4] == no_trial[4]
    assert trial_receipt(no_trial[3])["stopping_reason"] == "reviewed_board_absent"
    assert reference[4]["workday_recovery"] == dict(
        identity_unavailable=1, identity_eligible=1, admitted=1, overflow=0, admitted_contacted=0,
    )


@pytest.mark.parametrize("mode", ["b1a_off", "no_pause", "identity", "overflow", "contacted",
                                  "stored", "host", "unauthorized"])
def test_no_followup_for_ineligible_candidates(monkeypatch, mode):
    names = ["warm", "signal-a", "signal-b", "selected", "next"]
    targets = list(map(workday_target, names))
    states = history(targets)
    options = {}
    selected = targets[3]
    if mode == "b1a_off":
        options["b1a"] = False
    elif mode == "no_pause":
        options["second_status"] = 200
    elif mode == "identity":
        selected.workday_identity = {}
        states = history(targets)
        # Use the former approved route and fingerprint.
        options["selected"] = workday_target("selected")
    elif mode == "overflow":
        monkeypatch.setattr(scanner, "WORKDAY_RECOVERY_SOURCES_PER_SCAN", 1)
        states[source_health_key(targets[4])]["updated_at"] = (AS_OF - timedelta(hours=3)).isoformat()
    elif mode == "contacted":
        # Make selected one of the two triggers, after a successful page.
        states[source_health_key(targets[2])]["last_successful_authoritative_inventory"] = None
        options.update(second_status=200, trigger_on_last=True)
    elif mode == "stored":
        states[source_health_key(selected)]["cooldown_until"] = (AS_OF + timedelta(minutes=5)).isoformat()
    elif mode == "host":
        targets[3] = workday_target("selected", tenant="signal-a")
        states = history(targets)
        options["hints"] = ("90", None)
    elif mode == "unauthorized":
        options["selected"] = workday_target("unrelated")
    report, calls, supervisor, events, _, _ = run_fixture(monkeypatch, targets=targets, states=states, **options)
    assert supervisor.calls == 0
    if mode == "b1a_off":
        assert not any(event == d1.TRIAL_EVENT for event, _ in events)
    else:
        receipt = trial_receipt(events)
        assert receipt["evaluated"] and not receipt["candidate_retained"] and not receipt["worker_ready"]
        assert receipt["dispatch_grants"] == receipt["observed_posts"] == 0
        assert receipt["stopping_reason"] == {
            "no_pause": "no_qualifying_cross_host_pause",
            "identity": "identity_or_fingerprint_mismatch",
            "overflow": "reviewed_board_not_admitted",
            "contacted": "reviewed_board_already_contacted",
            "stored": "persistent_source_cooldown",
            "host": "host_cooldown",
            "unauthorized": "reviewed_board_absent",
        }[mode]
    if mode == "identity":
        assert report.results[3].stop_reason == "workday_recovery_identity_unavailable"
    if mode == "overflow":
        assert report.results[3].stop_reason == "workday_recovery_deferred"
        assert trial_receipt(events)["source"] == 4
    if mode == "stored":
        assert report.results[3].stop_reason == "cooldown_active"
    if mode == "host":
        assert report.results[3].error_type == "rate_limit_wait"
    if mode == "contacted":
        assert report.results[3].error_type == "rate_limited"
        assert [entry[1] for entry in calls if entry[0] == workday._expected_workday_host(selected)] == [0, 20]


@pytest.mark.parametrize("settings", [
    {"hints": ("180", None)}, {"hints": ("invalid", None)}, {"cutoff": 75},
    {"delay": 79}, {"hints": (None, "120")},
])
def test_holds_deadline_readiness_and_dashboard_cutoff(monkeypatch, settings):
    report, calls, supervisor, events, _, states = run_fixture(monkeypatch, **settings)
    assert len(calls) == 3
    assert supervisor.calls == ("delay" in settings)
    result = report.results[3]
    assert result.error_type == "rate_limit_backpressure"
    assert not result.authoritative_for_absence
    assert reconcile_source_health([result], states, as_of=AS_OF) == []
    receipt = trial_receipt(events)
    assert receipt["candidate_retained"] and not receipt["worker_ready"]
    assert receipt["dispatch_grants"] == receipt["observed_posts"] == 0
    assert receipt["stopping_reason"] == (
        "worker_readiness_failure" if "delay" in settings else
        "provider_restriction" if settings.get("hints", ())[0:1] == ("invalid",) else
        "insufficient_execution_headroom"
    )


@pytest.mark.parametrize("hints,earliest", [
    ((None, None), 62),
    (("72", None), 73),
    (((AS_OF + timedelta(seconds=72)).strftime("%a, %d %b %Y %H:%M:%S GMT"), None), 72),
])
def test_only_one_reviewed_slot_continues_after_both_holds(monkeypatch, hints, earliest):
    report, calls, supervisor, events, summary, _ = run_fixture(monkeypatch, hints=hints)
    initial_calls, resumed_calls = calls[:3], calls[3:]
    assert [call[2] for call in initial_calls] == [0, 1, 2]
    assert [call[1] for call in resumed_calls] == [0, 20]
    assert [call[2] for call in resumed_calls] == [earliest, earliest + 3]
    assert all(call[3] <= 6 for call in resumed_calls)
    assert supervisor.calls == 1
    assert report.results[0].authoritative_for_absence
    assert report.results[3].authoritative_for_absence
    assert report.results[3].fetched_count == 21
    assert report.results[4].error_type == "rate_limit_backpressure"
    assert len([row for event, row in events if event == "workday_result"]) == 5
    assert summary["workday_listing_posts"]["requests"] == 5
    assert summary["workday_recovery"]["admitted_contacted"] == 1
    assert summary["workday"]["enumeration_confirmed"] == summary["workday"]["authoritative_complete"] == 2
    assert summary["workday"]["enumeration_unavailable"] == 3
    assert summary["workday"]["request_admission_backpressure"] == 2
    receipt = trial_receipt(events)
    assert receipt["source"] == 4
    assert receipt["candidate_retained"] and receipt["worker_ready"] and receipt["enumeration_observed"]
    assert receipt["dispatch_grants"] == receipt["observed_posts"] == 2
    assert receipt["stopping_reason"] == "authoritative_completion"
    assert receipt["authoritative_complete"] and not receipt["partial_inventory"]
    assert datetime.fromisoformat(receipt["pause_activated_at"]) == AS_OF + timedelta(seconds=2)
    assert datetime.fromisoformat(receipt["eligible_at"]) == AS_OF + timedelta(seconds=earliest)
    assert receipt["wait_seconds"] >= 0
    assert receipt["execution_headroom_seconds"] == 92 - earliest
    assert receipt["phase_elapsed_seconds"] == earliest + 1


def test_enumeration_remains_independent_of_result_authority(monkeypatch):
    fetch = scanner.ADAPTERS["workday"]

    def positive_only(session, target, timeout):
        result = fetch(session, target, timeout)
        if isinstance(session, d1._ResumptionSession):
            return replace(result, result_authority=ResultAuthority.POSITIVE_ONLY)
        return result

    monkeypatch.setitem(scanner.ADAPTERS, "workday", positive_only)
    report, _, _, events, summary, _ = run_fixture(monkeypatch)
    assert report.results[3].fetched_count == 21
    assert not report.results[3].authoritative_for_absence
    assert summary["workday"]["enumeration_confirmed"] == 2
    assert summary["workday"]["authoritative_complete"] == 1
    assert trial_receipt(events)["enumeration_observed"]


@pytest.mark.parametrize("status,hint,expected", [
    (429, "120", "rate_limited"), (503, "120", "transient_upstream_http"),
    (403, "120", "rate_limit_wait"), (403, None, "access_blocked"),
    (302, None, "validation_identity_mismatch"),
    (404, None, "stale_board_identifier"), (422, None, "adapter_protocol_failure"),
])
def test_stop_at_first_restriction_before_body_retry_redirect_or_fallback(monkeypatch, status, hint, expected):
    report, calls, _, events, _, states = run_fixture(monkeypatch, trial_status=status, trial_hint=hint)
    result = report.results[3]
    assert len(calls) == 4
    assert not result.authoritative_for_absence
    assert result.error_type == expected
    receipt = trial_receipt(events)
    assert receipt["additional_429"] == (status == 429)
    assert receipt["stronger_provider_restriction"] == (status != 429)
    assert receipt["stopping_reason"] == ("additional_http_429" if status == 429 else "stronger_provider_restriction")
    if hint:
        assert result.provider_retry_at == (AS_OF + timedelta(seconds=182)).isoformat()
        health, = reconcile_source_health([result], states, as_of=AS_OF)
        assert health["cooldown_until"] >= result.provider_retry_at


@pytest.mark.parametrize("total,max_posts,count", [(41, 2, 40), (21, 1, 20), (2000, 2, 20)])
def test_budget_preserves_partial_inventory_without_absence_authority(monkeypatch, total, max_posts, count):
    report, calls, _, events, summary, states = run_fixture(monkeypatch, total=total, max_posts=max_posts)
    assert len(calls[3:]) == (1 if total == 2000 else max_posts)
    result = report.results[3]
    assert result.fetched_count == count
    assert not result.scan_complete and not result.authoritative_for_absence
    assert summary["workday"]["enumeration_confirmed"] == 1
    assert summary["workday"]["enumeration_unavailable"] == (4 if total == 2000 else 3)
    receipt = trial_receipt(events)
    assert receipt["partial_inventory"] and receipt["enumeration_observed"]
    assert receipt["stopping_reason"] in {"request_budget_exhausted", "partial_inventory"}
    prior = states[source_health_key(result.target)]
    health, = reconcile_source_health([result], states, as_of=AS_OF)
    for field in ("cooldown_until", "consecutive_transient_failures", "last_failure_classification",
                  "last_successful_authoritative_inventory"):
        assert health[field] == prior[field]


@pytest.mark.parametrize("settings,additional", [
    ({"fail": True}, 1), ({"stall": True}, 1),
    ({"telemetry_failure": True}, 2), ({"no_telemetry": True}, 2),
])
def test_dispatch_count_independent_of_failure_or_telemetry(monkeypatch, settings, additional):
    report, calls, supervisor, events, summary, states = run_fixture(monkeypatch, total=41, **settings)
    assert len(calls) == 3 + additional
    assert [event for event, _ in supervisor.messages].count("post_started") == additional
    assert not report.results[3].authoritative_for_absence
    if settings.get("telemetry_failure"):
        assert summary["workday_listing_posts"] is None
        assert trial_receipt(events)["dispatch_grants"] == trial_receipt(events)["observed_posts"] == 2
    if settings.get("stall"):
        assert report.results[3].error_type == "rate_limit_backpressure"
        assert reconcile_source_health([report.results[3]], states, as_of=AS_OF) == []
        assert summary["workday"]["enumeration_unavailable"] == 4
        assert not trial_receipt(events)["enumeration_observed"]


def test_full_registry_reconciles_every_slot(monkeypatch):
    targets = configure_student_targets(load_target_companies(apply_reliability_repairs=True))
    first_four = []
    for target in targets:
        if target.platform == "workday" and has_authoritative_workday_binding(target):
            if all(workday._expected_workday_host(target) != workday._expected_workday_host(other)
                   for other in first_four):
                first_four.append(target)
                if len(first_four) == 4:
                    break
    ordered = first_four + [target for target in targets if target not in first_four]
    for key in scanner.ADAPTERS.keys() - {"workday"}:
        monkeypatch.setitem(scanner.ADAPTERS, key, lambda *_: AdapterResult(jobs=[]))
    states = history(first_four)
    before = run_fixture(monkeypatch, targets=ordered, states=states, enabled=False)
    after = run_fixture(monkeypatch, targets=ordered, states=states)
    for report, _, _, events, summary, _ in (before, after):
        assert len(report.results) == 533
        assert len([row for _, row in events if "outcome" in row]) == 108
        assert summary["all_sources"]["represented"] == 533
        assert summary["workday"]["represented"] == 108
    assert before[4]["workday_recovery"]["admitted_contacted"] == 0
    assert after[4]["workday_recovery"]["admitted_contacted"] == 1
    assert len(after[1]) - len(before[1]) == 2
    assert after[4]["workday_listing_posts"]["requests"] == len(after[1])
    assert before[4]["workday_listing_posts"]["requests"] == len(before[1])
    assert after[4]["workday"]["enumeration_confirmed"] == before[4]["workday"]["enumeration_confirmed"] + 1
    assert after[4]["workday"]["enumeration_unavailable"] == before[4]["workday"]["enumeration_unavailable"] - 1
    assert after[0].results[3].authoritative_for_absence
    assert [r.to_coverage_dict() for r in before[0].results if r.target is not first_four[3]] == [
        r.to_coverage_dict() for r in after[0].results if r.target is not first_four[3]
    ]


@pytest.mark.parametrize("scenario", ["success", "stall", "slow_body", "hold", "lost_telemetry"])
@pytest.mark.parametrize("delay", [0, 0.35], ids=["ordinary", "delayed"])
def test_real_spawn_readiness_deadline_and_hold_delivery(scenario, delay):
    before = time.monotonic()
    messages = list(d1._deadline_messages(
        trial_worker, deadline=before + 35, request_seconds=0.7,
        max_dispatches=2, report_status=True, kwargs=dict(scenario=scenario, delay=delay),
    ))
    assert messages[-1] == ("supervision", (1, None if scenario == "success" else "request_watchdog"))
    messages = messages[:-1]
    if scenario == "lost_telemetry":
        assert messages == [("ready", None), ("dispatch", None)]
        assert time.monotonic() - before < 20
        return
    kinds = [kind for kind, _ in messages if kind != "enumeration_result"]
    assert kinds[:3] == ["ready", "dispatch", "post_started"]
    if scenario == "success":
        assert kinds[3:] == ["headers", "request_finished", "result"]
        assert messages[-1][1].authoritative_for_absence
        evidence, = [data for kind, data in messages if kind == "enumeration_result"]
        assert d1.enumeration_completed(*evidence) is True
    elif scenario == "stall":
        assert kinds[3:] == []
    else:
        assert kinds[3:] == ["headers"]
        if scenario == "hold":
            assert messages[-1][1][:3] == (429, True, 120)
            assert messages[-1][1][3] is not None
        else:
            assert messages[-1][1] == (200, False, None, None)
    assert time.monotonic() - before < 20


def test_real_spawn_deadline_includes_delayed_startup():
    before = time.monotonic()
    assert list(d1._deadline_messages(
        delayed_until_deadline, deadline=before + 0.5, request_seconds=0.2, kwargs={},
    )) == []
    assert time.monotonic() - before < 3


def test_real_spawn_delayed_delivery_survives_phase_cancellation():
    before = time.monotonic()
    assert list(d1._deadline_messages(
        deliver_then_stall, seconds=2, kwargs={"delay": 0.35},
    )) == ["first result"]
    assert time.monotonic() - before < 4


@pytest.mark.parametrize("scenario", ["dashboard", "stall", "lost_telemetry", "startup_deadline"])
def test_dashboard_filters_in_real_spawn(monkeypatch, tmp_path, capsys, scenario):
    target = workday_target("dashboard-fixture")
    monkeypatch.setenv("GITHUB_EVENT_NAME", "schedule")
    monkeypatch.setenv("PING_WORKDAY_RECOVERY_IDENTITY_GATE", "true")
    monkeypatch.setenv("PING_WORKDAY_POST_PAUSE_TRIAL", "true")
    monkeypatch.delenv("PING_WORKDAY_ADAPTIVE_SCHEDULER", raising=False)
    monkeypatch.setattr(d1, "REVIEWED_BOARD", approval(target))
    args = dashboard.parse_args(["--skip-sheets", "--locations", "Canada", "Remote", "--max-jobs", "10"])
    profile = dashboard.load_candidate_profile(args.candidate_profile)
    profile = replace(profile, geography=replace(profile.geography, willing_to_relocate=False))
    path = tmp_path / "receipts.jsonl"
    path.touch()
    reporter = PublicCIReporter(path)
    telemetry = WorkdayTelemetry(reporter.emit)
    terminal = []
    pipeline = dashboard.build_pipeline(
        args, [target], profile, as_of=AS_OF, source_health=history([target], warm=0),
        result_observer=terminal.append, workday_telemetry=telemetry,
        dashboard_deadline=time.monotonic() + 2400,
    )
    current = pipeline.company_careers_scanner
    current.max_workers = 1
    throttle = current._session_factory.__self__
    now = time.monotonic()
    # The synthetic initial pause already elapsed for 59 seconds. The stock
    # admission path still observes its final second and the child waits it out.
    throttle.first_pause = now - 59
    throttle._paused_until = now + 1
    throttle._paced_until = now + 61
    supervise = d1._deadline_messages

    def offline_spawn(worker, *, kwargs, **supervision):
        assert worker is d1._run_resumption
        assert supervision["request_seconds"] == 6
        assert supervision["deadline"] == throttle.first_pause + 90
        assert supervision["max_dispatches"] == 2
        if scenario == "startup_deadline":
            # Force this test-only supervisor into its startup expiry boundary.
            supervision["deadline"] = time.monotonic() + 0.5
        return supervise(
            trial_worker, kwargs={**kwargs, "scenario": scenario,
                                  "delay": 2 if scenario == "startup_deadline" else 0},
            **supervision,
        )

    monkeypatch.setattr(d1, "_deadline_messages", offline_spawn)

    def no_parent_transport(*args, **kwargs):
        pytest.fail("The initial pause must reject this source before transport")

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", no_parent_transport)
    report = current.scan(
        keywords=pipeline.keywords, locations=pipeline.locations, max_jobs_per_company=pipeline.max_jobs_per_site,
        job_filter=pipeline.company_careers_job_filter, location_filter=pipeline.company_careers_location_filter,
    )
    row, = report.results
    assert terminal == [row] and row.target is target
    assert reporter.emit("acquisition_summary", **telemetry.acquisition_summary(finished=True))
    events, rejected = _read_public_events(path)
    assert rejected == 0
    receipt, = [event for event in events if event["type"] == d1.TRIAL_EVENT]
    acquisition, = [event for event in events if event["type"] == "acquisition_summary"]
    _PublicReportRenderer(events, rejected, wrapper_runtime_seconds=0).print_log()
    assert d1.TRIAL_EVENT in capsys.readouterr().out
    assert receipt["evaluated"] and receipt["source"] == 1 and receipt["candidate_retained"]
    assert receipt["worker_ready"] == (scenario != "startup_deadline")
    assert receipt["execution_headroom_seconds"] == pytest.approx(30, abs=0.1)
    assert receipt["wait_seconds"] >= 0
    assert acquisition["workday"]["request_admission_backpressure"] == 1
    assert acquisition["workday"]["adapter_invoked"] == acquisition["workday"]["represented"] == 1
    if scenario == "dashboard":
        assert row.authoritative_for_absence and row.fetched_count == 21
        assert [job.title for job in row.jobs] == ["Software Engineering Intern"]
        assert row.exclusion_counts == {"location": 1, "defense": 1, "job_type": 18}
        assert acquisition["workday"]["enumeration_confirmed"] == 1
        assert acquisition["workday"]["enumeration_unavailable"] == 0
        assert acquisition["workday"]["authoritative_complete"] == 1
        assert acquisition["workday_listing_posts"]["requests"] == 2
        assert receipt["dispatch_grants"] == receipt["observed_posts"] == 2
        assert receipt["enumeration_observed"] and receipt["authoritative_complete"]
        assert receipt["stopping_reason"] == "authoritative_completion"
    else:
        assert row.error_type == "rate_limit_backpressure" and not row.authoritative_for_absence
        assert acquisition["workday"]["enumeration_confirmed"] == 0
        assert acquisition["workday"]["enumeration_unavailable"] == 1
        assert acquisition["workday"]["authoritative_complete"] == 0
        assert not receipt["enumeration_observed"]
        assert receipt["dispatch_grants"] == (scenario != "startup_deadline")
        assert receipt["observed_posts"] == (scenario == "stall")
        expected = "phase_deadline" if scenario == "startup_deadline" else "request_watchdog"
        assert receipt["supervisor_stop"] == receipt["stopping_reason"] == expected
        posts = acquisition["workday_listing_posts"]
        if scenario == "lost_telemetry":
            assert posts is None
        else:
            assert posts["requests"] == (scenario == "stall")


def test_transport_fence_denies_supplemental_contact_before_admission():
    target = workday_target("fixture")
    clock = Clock()
    throttle = WorkdayThrottle(**clock.timing())
    reviewed = approval(target)
    session = d1._ResumptionSession(throttle, None, target, reviewed, None, 90)
    base_body = workday._body_variants(0, {})[0]
    for method, url, body in (
        ("GET", reviewed.url, None),
        ("POST", reviewed.url + "?alternate=true", base_body),
        ("POST", reviewed.url.replace("/External/", "/Other/"), base_body),
        ("POST", reviewed.url, {**base_body, "offset": 20}),
        ("POST", reviewed.url, {**base_body, "appliedFacets": {"location": ["other"]}}),
    ):
        with pytest.raises(workday._RequestBudgetExceeded):
            session.request(method, url, json=body, timeout=6)
    assert session.posts == throttle._next_start == 0


def test_d1_reversal_is_exact_and_precedes_existing_reversals(tmp_path):
    from copy import deepcopy
    from scripts import validate_closeout_recovery as proof

    record = proof.recovery_revision(proof.D1_REVISION, proof.D1_REVISION_SHA256)
    later_revisions = (
        (proof.WORKDAY_COST_REVISION, proof.WORKDAY_COST_REVISION_SHA256),
        (proof.ADP_LOCATIONS_REVISION, proof.ADP_LOCATIONS_REVISION_SHA256),
        (proof.FAILURE_DIAGNOSTICS_REVISION, proof.FAILURE_DIAGNOSTICS_REVISION_SHA256),
        (proof.SHOPIFY_ROLE_BROWSER_REVISION, proof.SHOPIFY_ROLE_BROWSER_REVISION_SHA256),
        (proof.EIGHTFOLD_REVISION, proof.EIGHTFOLD_REVISION_SHA256),
    )
    for path, change in record.items():
        raw = (proof.ROOT / path).read_bytes()
        for revision, checksum in later_revisions:
            raw = proof.restore_runtime_revision(path, raw, proof.recovery_revision(revision, checksum))
        assert proof.digest(raw) == change["patched_sha256"]
        before = proof.restore_runtime_revision(path, raw, record)
        assert proof.digest(before) == change["original_sha256"]
        assert proof.before_recovery_revision(path, raw) == proof.before_recovery_revision(path, before)
        assert proof.before_recovery_revision(path, before) != raw
        with pytest.raises(ValueError, match="Unexpected Workday resumption runtime"):
            proof.before_recovery_revision(path, raw + b"\n")
        tampered = deepcopy(record)
        tampered[path]["original_sha256"] = change["patched_sha256"]
        with pytest.raises(ValueError, match="reversal failed"):
            proof.restore_runtime_revision(path, raw, tampered)
    tampered_path = tmp_path / "runtime-reversal.json"
    tampered_path.write_bytes(proof.D1_REVISION.read_bytes() + b"\n")
    with pytest.raises(ValueError, match="reversal record changed"):
        proof.recovery_revision(tampered_path, proof.D1_REVISION_SHA256)


def test_hold_survives_worker_loss_before_terminal_result(monkeypatch):
    target = workday_target("selected")
    clock = Clock()
    throttle = d1.ResumptionThrottle(approval(target), 2400, **clock.timing())
    throttle.first_pause = 0
    throttle._paused_until = 60
    # Production worker-loss delivery sequence. The real spawned counterpart
    # above exercises the same sequence at the header/body boundary.
    provider_until = (AS_OF + timedelta(seconds=180)).isoformat()
    monkeypatch.setattr(d1, "_deadline_messages", lambda *_args, **_kwargs: iter([
        ("ready", None), ("dispatch", None), ("post_started", 60),
        ("headers", (429, True, 120, provider_until)),
    ]))
    initial = scanner.CompanyScanResult(
        target=target, error_type="rate_limit_backpressure",
        status=scanner.CoverageStatus.COOLDOWN_SKIPPED,
    )
    result = throttle.resume(
        initial, targets=[target], states={}, timeout=60, mappings=[], options={}, telemetry=None,
    )
    assert result.provider_retry_at == provider_until
    assert result.error_type == "rate_limited" and not result.authoritative_for_absence
    assert reconcile_source_health([result], {}, as_of=AS_OF)[0]["cooldown_until"] == provider_until


def test_unserializable_acquisition_preserves_original_deferral(monkeypatch):
    from pickle import PickleError

    def unsupported_worker(*args, **kwargs):
        raise PickleError("unsupported scan options")

    monkeypatch.setattr(d1, "_deadline_messages", unsupported_worker)
    target = workday_target("selected")
    clock = Clock()
    throttle = d1.ResumptionThrottle(approval(target), 2400, **clock.timing())
    throttle.first_pause = 0
    throttle._paused_until = 60
    initial = scanner.CompanyScanResult(
        target=target, error_type="rate_limit_backpressure",
        status=scanner.CoverageStatus.COOLDOWN_SKIPPED,
    )
    result = throttle.resume(
        initial, targets=[target], states={}, timeout=60, mappings=[], options={}, telemetry=None,
    )
    assert result is initial
    assert reconcile_source_health([result], {}, as_of=AS_OF) == []
