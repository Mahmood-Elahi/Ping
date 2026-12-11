import json
from copy import deepcopy

import requests

from scripts.public_ci_report import PublicCIReporter, validate_public_event
from scripts.run_public_ci_step import _PublicReportRenderer, _read_public_events
from src.scraper.company_careers import scanner
from src.scraper.company_careers.failure_diagnostics import AcquisitionFailureObservation
from src.scraper.company_careers.models import (
    AdapterError,
    CompanyTarget,
    SourceScanMetadata,
    publish_source_scan_metadata,
)
from src.scraper.company_careers.mutable_collection import mark_collection_changed


class FixtureHTTP(requests.adapters.BaseAdapter):
    def __init__(self, code=200, raw=None):
        self.code = code
        self.raw = raw
        self.calls = []

    def send(self, request, **kwargs):
        self.calls.append((request.method, request.url))
        response = requests.Response()
        response.status_code = self.code
        response.request = request
        response.url = request.url
        response.headers["Content-Type"] = "application/json"
        if self.raw is None:
            response._content = json.dumps({
                "jobs": [{"name": "private-value@example.test"}],
                "total": 21,
                "secret-private-key": "private-body",
            }).encode()
        else:
            response.raw = self.raw
        return response

    def close(self):
        pass


def test_scanner_failure_retains_sanitized_boundary_via_production_reporter(monkeypatch, tmp_path, capsys):
    http = FixtureHTTP()
    session = requests.Session()
    session.mount("https://", http)
    target = CompanyTarget(name="Test Employer", platform="phenom", careers_url="https://careers.example.test")
    report_path = tmp_path / "report.jsonl"
    report_path.touch()
    reporter = PublicCIReporter(report_path)

    def fetch(active_session, *_args):
        response = active_session.get("https://careers.example.test/search-results", params={
            "from": 20, "session_token": "private-query",
        })
        assert response.json()["total"] == 21
        metadata = SourceScanMetadata(
            pages_requested=3, pages_completed=2, total_available=21,
            initial_total_available=20, final_total_observed=21,
            total_count_changed=True, jobs_normalized=20,
            source_identity_status="validated", rejected_record_count=1,
            diagnostics=[{"error": "missing_stable_location private-name"}],
        )
        mark_collection_changed(metadata, offset=20, overlap_count=1)
        publish_source_scan_metadata(active_session, metadata)
        raise AdapterError("Collection changed during pagination private-exception")

    monkeypatch.setitem(scanner.ADAPTERS, "phenom", fetch)
    result, = scanner.CompanyCareersScanner(
        targets=[target], session=session, result_observer=reporter.company_result,
        parent_source_mappings=[],
    ).scan().results
    assert not result.authoritative_for_absence
    assert len(http.calls) == 1 and "send" not in vars(session)
    events, rejected = _read_public_events(report_path)
    assert not rejected
    assert [event["type"] for event in events] == ["company", "source_failure"]
    failure = events[1]["evidence"]
    assert (failure["adapter"], failure["stage"], failure["exception"]) == (
        "phenom", "pagination", "adapter_error",
    )
    assert failure["http"] == {
        "stage": "listing", "method": "GET", "status": 200, "position": {"kind": "offset", "value": 20},
        "structure": {"media": "json", "body_shape": "object", "declared_bytes": None, "fields": ["total", "jobs"]},
    }
    assert failure["mutation"]["first_changed_offset"] == 20
    assert failure["mutation"]["initial_total"] == 20
    assert failure["mutation"]["last_total"] == 21
    assert failure["mutation"]["overlapping_ids"] == 1
    assert failure["inventory"]["rejected_record_count"] == 1
    assert failure["rejections"] == ["missing_location"]
    _PublicReportRenderer(events, rejected, wrapper_runtime_seconds=0).print_log()
    rendered = capsys.readouterr().out
    assert "Inventory changed during traversal" in rendered
    for private in ("private-", "session_token", "example.test"):
        assert private not in rendered and private not in report_path.read_text()
    assert "failure_diagnostic" not in result.to_coverage_dict()

    for key, unsafe in (("detail", "private-exception"), ("rejections", [["invalid_response"]])):
        tampered = deepcopy(events[1])
        tampered["evidence"][key] = unsafe
        assert validate_public_event(tampered) is None
    tampered = deepcopy(events[1])
    tampered["evidence"]["http"]["structure"]["fields"].append("private-body")
    assert validate_public_event(tampered) is None


def test_read_error_retains_http_headers_and_numeric_post_position():
    class BrokenStream:
        def stream(self, *_args, **_kwargs):
            raise requests.exceptions.ChunkedEncodingError("private raw error")

    session = requests.Session()
    http = FixtureHTTP(raw=BrokenStream())
    session.mount("https://", http)
    observation = AcquisitionFailureObservation("workday")
    try:
        with observation.watch(session):
            session.post("https://jobs.example.test/wday/cxs/test/External/jobs",
                         json={"offset": 40, "searchText": "private-query"})
    except requests.exceptions.ChunkedEncodingError as exc:
        evidence = observation.failure({}, exc=exc)
    else:
        raise AssertionError("the transport failure should propagate")
    assert len(http.calls) == 1
    assert evidence["http"]["status"] == 200
    assert evidence["http"]["position"] == {"kind": "offset", "value": 40}
    assert evidence["http"]["structure"]["body_shape"] is None
    assert evidence["detail"] == "transport_failure"
    assert "private" not in json.dumps(evidence)


def test_streaming_body_is_not_consumed_by_observer():
    class Unreadable:
        def stream(self, *_args, **_kwargs):
            raise AssertionError("diagnostics attempted to consume a streaming body")

    session = requests.Session()
    session.mount("https://", FixtureHTTP(raw=Unreadable()))
    observation = AcquisitionFailureObservation("static_html")
    with observation.watch(session):
        response = session.get("https://jobs.example.test/jobs", stream=True)
    assert response._content_consumed is False
    assert observation.failure({})["http"]["status"] == 200


def test_healthy_results_and_admission_do_not_report_a_spurious_http_failure():
    evidence = AcquisitionFailureObservation("workday")
    assert evidence.failure({"scan_complete": True}) is None
    assert evidence.failure({"source_health_code": "healthy_discovery_only"}) is None
    row = evidence.failure({}, classification="rate_limit_backpressure")
    assert row["http"]["status"] is None
    assert row["stage"] == row["detail"] == "admission"
