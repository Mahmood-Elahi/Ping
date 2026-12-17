"""Offline telemetry tests against the scheduled scanner and physical send path."""

from datetime import datetime, timedelta, timezone
import json
from types import SimpleNamespace
from urllib.parse import urlsplit

import pytest
import requests

from scripts.public_ci_report import PublicCIReporter, validate_public_event
from scripts.run_public_ci_step import _PublicReportRenderer, _read_public_events
from src.scraper.company_careers import scanner
from src.scraper.company_careers.models import CompanyTarget
from src.scraper.company_careers.source_cooldown import reconcile_source_health, source_health_key
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry, authoritative_coverage
from src.scraper.company_careers.workday_throttle import WorkdayRateLimit, WorkdayThrottle
from tests.test_phase4_workday_protocol import identity, target


AS_OF = datetime(2026, 11, 30, tzinfo=timezone.utc)


def workday_target(name, *, tenant=None):
    tenant = tenant or name
    host = f"{tenant}.wd1.myworkdayjobs.com"
    return target(
        name=name, tenant=tenant, allowed_apply_hosts=[host],
        workday_identity=dict(
            identity(), expected_employer_name=name, expected_workday_tenant=tenant,
            expected_workday_hostname=host, expected_apply_hostname=host,
            official_binding_target_url=f"https://{host}/External",
        ),
    )


def fake_response(request, status, *, retry_after=None):
    response = requests.Response()
    response.status_code = status
    response.url = request.url
    response._content = b'{"total":0,"jobPostings":[],"facets":[]}'
    response._content_consumed = True
    if retry_after is not None:
        response.headers["Retry-After"] = retry_after
    return response


def test_scheduled_telemetry_reconciles_posts_queue_and_outcomes(monkeypatch, tmp_path, capsys):
    names = ("overflow", "blocked", "blocked-alias", "warm", "held", "other", "active")
    targets = [workday_target(name, tenant="blocked" if name == "blocked-alias" else name) for name in names]
    by_name = {target.name: source_health_key(target) for target in targets}
    active_until = AS_OF + timedelta(hours=1)
    states = {
        by_name["warm"]: {"last_successful_authoritative_inventory": AS_OF.isoformat()},
        by_name["blocked"]: {
            "cooldown_until": (AS_OF - timedelta(hours=2)).isoformat(),
            "updated_at": (AS_OF - timedelta(hours=3)).isoformat(),
        },
        by_name["overflow"]: {"cooldown_until": (AS_OF - timedelta(hours=1)).isoformat()},
        by_name["active"]: {"cooldown_until": active_until.isoformat()},
    }
    monkeypatch.setattr(scanner, "WORKDAY_RECOVERY_SOURCES_PER_SCAN", 1)
    path = tmp_path / "report.jsonl"
    path.touch()
    reporter = PublicCIReporter(path)

    def scan(telemetry):
        now = 0.0
        calls = []

        def wait(seconds):
            nonlocal now
            now += seconds

        def dispatch(adapter, request, **kwargs):
            host = urlsplit(request.url).hostname.split(".")[0]
            calls.append((host, now, request.body))
            wait(0.25)
            status = 429 if host in {"blocked", "held"} else 200
            header = "90" if host == "blocked" else "invalid-header-secret" if host == "held" else None
            return fake_response(request, status, retry_after=header)

        monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
        throttle = WorkdayThrottle(clock=lambda: now, sleep=wait, wall_clock=lambda: AS_OF.timestamp() + now)
        report = scanner.CompanyCareersScanner(
            targets=targets, max_workers=3, session_factory=throttle.session,
            cooldown_states=states, as_of=AS_OF, workday_telemetry=telemetry,
        ).scan()
        return calls, report

    baseline_calls, baseline = scan(None)
    calls, report = scan(WorkdayTelemetry(reporter.emit))
    assert calls == baseline_calls
    assert [host for host, _, _ in calls] == ["warm", "blocked", "held"]
    assert [result.to_coverage_dict() for result in report.results] == [
        result.to_coverage_dict() for result in baseline.results
    ]
    assert report.authoritative_source_scopes() == baseline.authoritative_source_scopes()
    assert reconcile_source_health(report.results, states, as_of=AS_OF) == reconcile_source_health(
        baseline.results, states, as_of=AS_OF,
    )
    assert {r.target.name for r in report.results if r.authoritative_for_absence} == {"warm"}
    reporter.emit("authoritative_coverage", **authoritative_coverage(targets, report.results, states, as_of=AS_OF))

    events, rejected = _read_public_events(path)
    assert rejected == 0
    queue = {e["name"]: (e["queue"], e["position"]) for e in events if e["type"] == "workday_queue"}
    assert queue == {
        "warm": ("staged", 1), "blocked": ("staged", 2), "blocked-alias": ("staged", 3),
        "held": ("staged", 4), "other": ("staged", 5), "active": ("staged", 6),
        "overflow": ("recovery_overflow", 2),
    }
    posts = [e for e in events if e["type"] == "workday_post"]
    assert [e["source"] for e in posts] == [4, 2, 5]
    assert [e["sequence"] for e in posts] == [1, 2, 3]
    assert [e["gap_seconds"] for e in posts] == [None, 1.0, 1.0]
    assert [e["start_seconds"] for e in posts] == [0.0, 1.0, 2.0]
    assert [e["latency_seconds"] for e in posts] == [0.25] * 3
    assert [e["status"] for e in posts] == [200, 429, 429]
    assert [e["retry_after"] for e in posts] == ["missing", "parsed", "invalid"]
    assert posts[1]["retry_after_seconds"] == 90.0
    provider_deadline = AS_OF + timedelta(seconds=91.25)
    assert posts[1]["cooldown_until"] == provider_deadline.isoformat()
    holds = [e for e in events if e["type"] == "workday_deferral"]
    assert [(e["source"], e["reason"]) for e in holds] == [(3, "host_cooldown"), (6, "cross_host_pause")]
    assert holds[0]["host_id"] == posts[1]["host_id"]
    assert holds[0]["cooldown_until"] == posts[1]["cooldown_until"]
    assert holds[1]["hold_seconds"] == 60
    skipped = {e["source"]: e for e in events if e["type"] == "workday_result" and e["outcome"] == "skipped"}
    assert skipped[7]["cooldown_until"] == active_until.isoformat()
    assert skipped[1]["reason"] == "workday_recovery_deferred"

    renderer = _PublicReportRenderer(events, rejected, wrapper_runtime_seconds=30)
    renderer.print_log()
    summary_path = tmp_path / "summary.md"
    renderer.append_job_summary(str(summary_path), return_code=0)
    log = capsys.readouterr().out
    assert '"host_id"' in log and '"physical_posts":1' in log
    assert 'physical_posts=1, statuses={"429": 1}' in log
    assert "adapter_attempted=5, completed=1" in log
    assert "sources_with_post=3, physical_posts=3, http_429=2" in log
    assert "rolling_24h=1/7" in summary_path.read_text()
    assert "invalid-header-secret" not in log
    assert "myworkdayjobs.com" not in log


def test_transport_receipts_distinguish_body_failure_and_later_physical_429(monkeypatch):
    events = []
    telemetry = WorkdayTelemetry(lambda event_type, **fields: events.append((event_type, fields)))
    current = workday_target("example")
    telemetry.queue(staged=[], shared=[(0, current)], deferred=[], recovery_limit=16)
    time = [0.0]
    policy = WorkdayThrottle(
        clock=lambda: time[0], sleep=lambda delay: time.__setitem__(0, time[0] + delay),
        wall_clock=lambda: AS_OF.timestamp() + time[0],
    )
    session = policy.session()
    session.telemetry = telemetry
    session.telemetry_source = telemetry.source(current)
    url = "https://example.wd1.myworkdayjobs.com/wday/cxs/example/External/jobs"
    calls = []

    class BrokenBody:
        def stream(self, *_args, **_kwargs):
            raise requests.ReadTimeout("private upstream diagnostic")

    def dispatch(adapter, request, **kwargs):
        calls.append(request.url)
        time[0] += 0.5
        if len(calls) == 1:
            response = requests.Response()
            response.status_code = 503
            response.raw = BrokenBody()
            return response
        return fake_response(request, 429, retry_after="0")

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    with pytest.raises(requests.ReadTimeout):
        session.post(url)
    with pytest.raises(WorkdayRateLimit) as limited:
        session.post(url)
    with pytest.raises(WorkdayRateLimit) as held:
        session.post(url)
    assert limited.value.physical and not held.value.physical
    assert calls == [url, url]
    posts = [fields for kind, fields in events if kind == "workday_post"]
    assert [post["status"] for post in posts] == [503, 429]
    assert [post["latency_seconds"] for post in posts] == [0.5, 0.5]
    assert posts[1]["host_gap_seconds"] == 1
    assert posts[1]["retry_after_seconds"] == 0
    assert events[-1][1]["reason"] == "source_429"


def test_rolling_authority_uses_exact_configured_keys_and_24_hour_window():
    current, recent, stale, future = [workday_target(name) for name in ("current", "recent", "stale", "future")]
    other = CompanyTarget(name="Other", platform="greenhouse", slug="other")
    obsolete = workday_target("stale", tenant="old-tenant")
    states = {
        source_health_key(target): {
            "last_successful_authoritative_inventory": timestamp.isoformat(),
            "updated_at": AS_OF.isoformat(),
        }
        for target, timestamp in (
            (recent, AS_OF - timedelta(hours=23)), (stale, AS_OF - timedelta(hours=24)),
            (future, AS_OF + timedelta(minutes=1)), (other, AS_OF - timedelta(hours=5)),
            (obsolete, AS_OF),
        )
    }
    results = [SimpleNamespace(target=target, authoritative_for_absence=authority) for target, authority in (
        (current, True), (recent, False), (obsolete, True),
    )]
    assert authoritative_coverage([current, recent, stale, future, other], results, states, as_of=AS_OF) == {
        "configured_sources": 5, "authoritative_sources": 1, "rolling_authoritative_sources": 3,
        "configured_workday": 4, "authoritative_workday": 1, "rolling_authoritative_workday": 2,
    }


def test_workday_public_boundary_rejects_raw_transport_content_and_preserves_scan_slots(monkeypatch, tmp_path):
    post = {
        "v": 1, "type": "workday_post", "source": 1, "host_id": "a" * 16, "sequence": 1,
        "start_seconds": 0, "latency_seconds": 0.2, "gap_seconds": None, "host_gap_seconds": None,
        "status": 429, "retry_after": "missing", "retry_after_seconds": None,
        "cooldown_until": AS_OF.isoformat(),
    }
    assert validate_public_event(post)
    for changes in (
        {"url": "https://example.wd1.myworkdayjobs.com/private"}, {"host_id": "example.wd1.myworkdayjobs.com"},
        {"retry_after": "untrusted raw header"}, {"cooldown_until": "invalid\n::error::injected"},
        {"status": True}, {"latency_seconds": float("nan")}, {"latency_seconds": 10**350},
    ):
        assert validate_public_event({**post, **changes}) is None
    monkeypatch.setattr("scripts.run_public_ci_step.MAX_WORKDAY_EVENTS", 1)
    path = tmp_path / "report.jsonl"
    normal = {"v": 1, "type": "run_start", "configured_companies": 533}
    path.write_text("".join(json.dumps(event) + "\n" for event in (post, post, normal)))
    events, rejected = _read_public_events(path)
    assert [event["type"] for event in events] == ["workday_post", "run_start"]
    assert rejected == 1


def test_proven_recovery_head_rotates_under_unchanged_backpressure():
    targets = [workday_target(f"board{i}") for i in range(45)]
    old = (AS_OF - timedelta(days=1)).isoformat()
    states = {source_health_key(t): {"cooldown_until": old, "last_successful_authoritative_inventory": old}
              for t in targets[1:]}
    states[source_health_key(targets[0])] = {"last_successful_authoritative_inventory": AS_OF.isoformat()}
    heads = set()
    for i in range(44):
        plan = scanner.CompanyCareersScanner(
            targets=targets, cooldown_states=states, workday_recovery_identity_gate=True,
            as_of=AS_OF + timedelta(hours=6*i), parent_source_mappings=[],
        )._plan_workday_recovery()
        assert len(plan.admitted) == 16 and len(plan.overflow) == 28 and plan.staged[0][0] == 0
        heads.add(plan.admitted[0][0])
    assert heads == set(range(1, 45))


def test_service_hold_blocks_alias_only_and_survives_in_receipts(monkeypatch):
    calls = []

    def dispatch(_, request, **kwargs):
        calls.append(request.url)
        return fake_response(request, 503, retry_after="120")

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    policy = WorkdayThrottle(clock=lambda: 0, wall_clock=AS_OF.timestamp)
    session = policy.session()
    url = "https://same.wd1.myworkdayjobs.com/wday/cxs/same/External/jobs"
    assert session.post(url).status_code == 503
    assert session.service_retry_at == (AS_OF + timedelta(seconds=120)).isoformat()
    with pytest.raises(WorkdayRateLimit) as exc:
        policy.session().post(url.replace("External", "Other"))
    assert not exc.value.physical and calls == [url]


@pytest.mark.parametrize("status", [429, 503])
def test_hold_survives_unreadable_response_body(monkeypatch, status):
    class BrokenBody:
        def stream(self, *_args, **_kwargs):
            raise requests.ReadTimeout()

    def dispatch(_, request, **kwargs):
        response = requests.Response()
        response.status_code = status
        response.headers["Retry-After"] = "120"
        response.raw = BrokenBody()
        return response

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    policy = WorkdayThrottle(clock=lambda: 0, wall_clock=AS_OF.timestamp)
    url = "https://same.wd1.myworkdayjobs.com/wday/cxs/same/External/jobs"
    with pytest.raises(WorkdayRateLimit if status == 429 else requests.ReadTimeout):
        policy.session().post(url)
    with pytest.raises(WorkdayRateLimit) as held:
        policy.session().post(url)
    assert not held.value.physical and held.value.retry_at == (AS_OF + timedelta(seconds=120)).isoformat()
