from __future__ import annotations

from dataclasses import replace


import pytest

from src.scraper.company_careers.adapters import smartrecruiters
from src.scraper.company_careers.models import AdapterError
from src.scraper.company_careers.registry import load_target_companies


class Response:
    status_code = 200
    content = b"{}"
    text = ""
    headers = {"content-type": "application/json"}

    def __init__(self, payload: dict):
        self.payload = payload

    def json(self) -> dict:
        return self.payload


def _item(index: int, *, company_name: str = "ServiceNow") -> dict:
    job_id = str(744000000000000 + index)
    return {
        "id": job_id,
        "name": f"ServiceNow role {index}",
        "company": {"identifier": "ServiceNow", "name": company_name},
        "releasedDate": "2026-10-12T00:00:00Z",
        "location": {"fullLocation": "Calgary, AB, Canada"},
        "department": {"label": "Engineering"},
        "function": {"label": "Software Engineering"},
        "ref": (
            "https://api.smartrecruiters.com/v1/companies/ServiceNow/postings/"
            + job_id
        ),
    }


class GeneratedSession:
    def __init__(self, total: int):
        self.total = total
        self.calls: list[dict] = []

    def get(self, _url: str, **kwargs) -> Response:
        params = kwargs["params"]
        self.calls.append(params)
        offset = params["offset"]
        limit = params["limit"]
        count = max(0, min(limit, self.total - offset))
        return Response(
            {
                "offset": offset,
                "limit": limit,
                "totalFound": self.total,
                "content": [_item(offset + index) for index in range(count)],
            }
        )


class MovingTotalSession(GeneratedSession):
    def get(self, _url: str, **kwargs) -> Response:
        params = kwargs["params"]
        self.calls.append(params)
        offset = params["offset"]
        total = 697 if offset == 0 else 698
        return Response(
            {
                "offset": offset,
                "limit": params["limit"],
                "totalFound": total,
                "content": [_item(offset + index) for index in range(100)],
            }
        )


def _service_now():
    targets = [t for t in load_target_companies() if t.name == "ServiceNow"]
    assert len(targets) == 1
    return targets[0]


def test_servicenow_live_697_shape_completes_in_seven_listing_requests(monkeypatch) -> None:
    monkeypatch.setattr(smartrecruiters.time, "sleep", lambda _seconds: None)
    session = GeneratedSession(697)
    result = smartrecruiters.fetch_jobs(session, _service_now())

    assert len(session.calls) == 7
    assert len(result.inventory_items) == len(result.jobs) == 697
    assert result.item_failures == ()
    assert result.scan["scan_complete"] is True
    assert result.scan["terminal_evidence_type"] == "authoritative_total"
    assert result.scan["terminal_evidence_value"] == 697
    assert result.scan["source_identity_status"] == "validated"
    assert result.scan["detail_requests"] == 0
    assert all(job.url == f"https://jobs.smartrecruiters.com/ServiceNow/{job.job_id}" for job in result.jobs)


def test_servicenow_total_above_bound_fails_incomplete_without_truncation_authority(monkeypatch) -> None:
    monkeypatch.setattr(smartrecruiters.time, "sleep", lambda _seconds: None)
    session = GeneratedSession(801)
    result = smartrecruiters.fetch_jobs(session, replace(_service_now(), max_pages=8, max_jobs=800))

    assert len(session.calls) == 8
    assert len(result.inventory_items) == 800
    assert result.scan["scan_complete"] is False
    assert result.scan["safety_limit_reached"] is True
    assert result.scan["stop_reason"] == "maximum_results_reached"


def test_servicenow_total_movement_fails_after_bounded_restart(monkeypatch) -> None:
    monkeypatch.setattr(smartrecruiters.time, "sleep", lambda _seconds: None)
    session = MovingTotalSession(697)
    result = smartrecruiters.fetch_jobs(session, _service_now())

    assert len(session.calls) == 4
    assert result.scan["scan_complete"] is False
    assert result.scan["collection_changed_during_scan"] is True
    assert result.scan["collection_retry_exhausted"] is True
    assert result.scan["stop_reason"] == "collection_changed_during_scan"


def test_servicenow_duplicate_and_identity_mismatch_fail_closed() -> None:
    duplicate = _item(1)
    duplicate_page = Response(
        {"offset": 0, "limit": 100, "totalFound": 2, "content": [duplicate, duplicate]}
    )
    wrong_identity_page = Response(
        {
            "offset": 0,
            "limit": 100,
            "totalFound": 1,
            "content": [_item(1, company_name="Not ServiceNow")],
        }
    )

    class OnePage:
        def __init__(self, response: Response):
            self.response = response

        def get(self, _url: str, **_kwargs) -> Response:
            return self.response

    with pytest.raises(AdapterError, match="repeated stable job ID"):
        smartrecruiters.fetch_jobs(OnePage(duplicate_page), _service_now())
    with pytest.raises(AdapterError, match="mixed or ambiguous company identity"):
        smartrecruiters.fetch_jobs(OnePage(wrong_identity_page), _service_now())
