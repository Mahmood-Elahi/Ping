"""Legacy telemetry failures follow the same paths with A2 reporting enabled."""

import pytest
import requests

from src.scraper.company_careers import scanner
from src.scraper.company_careers.models import CoverageStatus
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry
from src.scraper.company_careers.workday_throttle import WorkdayThrottle
from tests.test_workday_telemetry import AS_OF, workday_target


@pytest.mark.parametrize(("failure", "error_type"), [
    (RuntimeError("fixture diagnostic"), "unexpected_error"),
    (requests.Timeout("fixture diagnostic"), "request_timeout"),
])
def test_source_lookup_failure_keeps_scanner_failure_classification(monkeypatch, failure, error_type):
    target = workday_target("lookup")
    telemetry = WorkdayTelemetry(lambda *_args, **_fields: True)
    invocations = []

    def fail_lookup(_target):
        raise failure

    def record_invocation(*_args):
        invocations.append(target.name)
        return []

    monkeypatch.setattr(telemetry, "source", fail_lookup)
    monkeypatch.setitem(scanner.ADAPTERS, "workday", record_invocation)
    throttle = WorkdayThrottle()
    report = scanner.CompanyCareersScanner(
        targets=[target], parent_source_mappings=[], max_workers=1,
        session_factory=throttle.session, as_of=AS_OF, workday_telemetry=telemetry,
    ).scan()

    result, = report.results
    assert result.status is CoverageStatus.FAILED_TECHNICAL
    assert result.error_type == error_type
    assert not result.authoritative_for_absence
    assert invocations == []


@pytest.mark.parametrize("method", ["host_id", "emit"])
def test_legacy_deferral_failure_escapes_without_dispatch(monkeypatch, method):
    host = "held.wd1.myworkdayjobs.com"
    url = f"https://{host}/wday/cxs/held/External/jobs"
    throttle = WorkdayThrottle(clock=lambda: 0.0, wall_clock=AS_OF.timestamp)
    throttle.throttled(host, "90")
    telemetry = WorkdayTelemetry(lambda *_args, **_fields: True)
    failure = RuntimeError(f"fixture {method} diagnostic")

    def fail_telemetry(*_args, **_kwargs):
        raise failure

    def unexpected_dispatch(*_args, **_kwargs):
        pytest.fail("The held listing request must not dispatch")

    monkeypatch.setattr(telemetry, method, fail_telemetry)
    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", unexpected_dispatch)
    with throttle.session() as session:
        session.telemetry = telemetry
        session.telemetry_source = 1
        with pytest.raises(RuntimeError) as error:
            session.post(url)
    assert error.value is failure
