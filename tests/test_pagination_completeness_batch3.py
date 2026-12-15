from __future__ import annotations

from dataclasses import replace


import pytest

from src.scraper.company_careers.adapters import smartrecruiters
from src.scraper.company_careers.models import AdapterError, CompanyTarget
from src.scraper.company_careers.registry import load_target_companies


class Response:
    content = b"{}"
    text = ""
    headers = {"content-type": "application/json"}
    status_code = 200

    def __init__(self, payload: dict):
        self.payload = payload

    def json(self) -> dict:
        return self.payload


class GeneratedBoschSession:
    def __init__(self, total: int):
        self.total = total
        self.calls: list[dict] = []

    def get(self, _url: str, **kwargs) -> Response:
        params = kwargs["params"]
        self.calls.append(params)
        offset = params["offset"]
        limit = params["limit"]
        count = max(0, min(limit, self.total - offset))
        content = [_bosch_item(offset + index) for index in range(count)]
        return Response(
            {
                "offset": offset,
                "limit": limit,
                "totalFound": self.total,
                "content": content,
            }
        )


class SequenceSession:
    def __init__(self, responses: list[Response]):
        self.responses = iter(responses)

    def get(self, _url: str, **_kwargs) -> Response:
        return next(self.responses)


def _bosch_item(index: int) -> dict:
    job_id = str(744000000000000 + index)
    return {
        "id": job_id,
        "name": f"Bosch role {index}",
        "company": {"identifier": "BoschGroup", "name": "Bosch Group"},
        "releasedDate": "2026-10-05T00:00:00Z",
        "location": {"fullLocation": "Calgary, AB, Canada"},
        "department": {"label": "Engineering"},
        "function": {"label": "Engineering"},
        "ref": (
            "https://api.smartrecruiters.com/v1/companies/BoschGroup/postings/"
            + job_id
        ),
    }


def _page(start: int, count: int, total: int) -> Response:
    return Response(
        {
            "offset": start,
            "limit": 100,
            "totalFound": total,
            "content": [_bosch_item(start + index) for index in range(count)],
        }
    )


def _candidate() -> CompanyTarget:
    return next(t for t in load_target_companies() if t.name == "Bosch")


def test_bosch_stable_authoritative_total_completes_at_49_pages(monkeypatch) -> None:
    monkeypatch.setattr(smartrecruiters.time, "sleep", lambda _seconds: None)
    session = GeneratedBoschSession(4_835)

    result = smartrecruiters.fetch_jobs(session, _candidate())

    assert len(session.calls) == 49
    assert len(result.inventory_items) == 4_835
    assert len(result.jobs) == 4_835
    assert result.scan["scan_complete"] is True
    assert result.scan["stop_reason"] == "reported_total_reached"
    assert result.scan["terminal_evidence_type"] == "authoritative_total"
    assert result.scan["terminal_evidence_value"] == 4_835
    assert result.scan["collection_changed_during_scan"] is False
    assert result.scan["safety_limit_reached"] is False


def test_bosch_candidate_cap_before_total_remains_incomplete(monkeypatch) -> None:
    monkeypatch.setattr(smartrecruiters.time, "sleep", lambda _seconds: None)
    session = GeneratedBoschSession(5_001)

    result = smartrecruiters.fetch_jobs(session, replace(_candidate(), max_pages=50, max_jobs=5000))

    assert len(session.calls) == 50
    assert len(result.inventory_items) == 5_000
    assert result.scan["scan_complete"] is False
    assert result.scan["safety_limit_reached"] is True
    assert result.scan["stop_reason"] == "maximum_results_reached"


def test_bosch_total_movement_retries_once_then_fails_closed(monkeypatch) -> None:
    monkeypatch.setattr(smartrecruiters.time, "sleep", lambda _seconds: None)
    responses = [
        _page(0, 100, 150),
        _page(100, 50, 151),
        _page(0, 100, 150),
        _page(100, 50, 151),
    ]
    target = CompanyTarget.from_dict(
        {
            **_candidate().__dict__,
            "max_pages": 2,
            "max_jobs": 200,
        }
    )

    result = smartrecruiters.fetch_jobs(SequenceSession(responses), target)

    assert len(result.jobs) == 100
    assert result.scan["scan_complete"] is False
    assert result.scan["collection_changed_during_scan"] is True
    assert result.scan["collection_retry_exhausted"] is True
    assert result.scan["stop_reason"] == "collection_changed_during_scan"


def test_smartrecruiters_ceiling_is_narrow_and_config_opt_in_is_required() -> None:
    assert smartrecruiters.MAX_PAGES == 50
    assert smartrecruiters.MAX_RESULTS == 5_000
    smartrecruiters.validate_target(_candidate())

    too_large = CompanyTarget.from_dict(
        {**_candidate().__dict__, "max_pages": 51, "max_jobs": 5_001}
    )
    with pytest.raises(AdapterError, match="max_pages cannot exceed 50"):
        smartrecruiters.validate_target(too_large)
