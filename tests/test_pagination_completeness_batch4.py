from __future__ import annotations


from src.scraper.company_careers.adapters import smartrecruiters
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


class GeneratedSgsSession:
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
                "content": [_sgs_item(offset + index) for index in range(count)],
            }
        )


def _sgs_item(index: int) -> dict:
    job_id = str(744000000000000 + index)
    return {
        "id": job_id,
        "name": f"SGS role {index}",
        "company": {"identifier": "SGS", "name": "SGS"},
        "releasedDate": "2026-10-05T00:00:00Z",
        "location": {"fullLocation": "Calgary, AB, Canada"},
        "department": {"label": "Engineering"},
        "function": {"label": "Engineering"},
        "ref": f"https://api.smartrecruiters.com/v1/companies/SGS/postings/{job_id}",
    }


def _candidate():
    return next(t for t in load_target_companies() if t.name == "SGS")


def test_sgs_stable_total_completes_and_overflow_fails_closed(monkeypatch) -> None:
    monkeypatch.setattr(smartrecruiters.time, "sleep", lambda _seconds: None)

    complete_session = GeneratedSgsSession(4_619)
    complete = smartrecruiters.fetch_jobs(complete_session, _candidate())
    assert len(complete_session.calls) == 47
    assert len(complete.jobs) == len(complete.inventory_items) == 4_619
    assert complete.scan["scan_complete"] is True
    assert complete.scan["terminal_evidence_type"] == "authoritative_total"
    assert complete.scan["terminal_evidence_value"] == 4_619
    assert complete.scan["safety_limit_reached"] is False

    overflow_session = GeneratedSgsSession(5_001)
    overflow = smartrecruiters.fetch_jobs(overflow_session, _candidate())
    assert len(overflow_session.calls) == 50
    assert len(overflow.inventory_items) == 5_000
    assert overflow.scan["scan_complete"] is False
    assert overflow.scan["safety_limit_reached"] is True
    assert overflow.scan["stop_reason"] == "maximum_results_reached"
