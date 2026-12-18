from __future__ import annotations

import json
import unittest


from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.adapters import bamboohr, startdate, ukg_pro
from src.scraper.company_careers.models import (
    AdapterError,
    CompanyTarget,
    source_scan_metadata,
)
from src.scraper.company_careers.registry import load_target_companies


class Response:
    def __init__(self, payload: object, *, url: str = "https://example.test", status: int = 200):
        self._payload = payload
        self.url = url
        self.status_code = status
        self.content = json.dumps(payload).encode()
        self.text = self.content.decode()

    def json(self) -> object:
        return self._payload


class Session:
    def __init__(self, responses: list[Response]):
        self.responses = list(responses)
        self.calls: list[tuple[str, dict]] = []

    def get(self, url: str, **kwargs: object) -> Response:
        self.calls.append((url, dict(kwargs)))
        response = self.responses.pop(0)
        if response.url in {"https://example.test", "https://jobs.example.test"}:
            response.url = url
        return response


class RequestedExpansionV3BatchEAdapterTests(unittest.TestCase):
    def test_12_bamboohr_uses_stable_public_share_urls(self):
        listing = {"meta": {"totalCount": 1}, "result": [{"id": "46", "jobOpeningName": "Engineer"}]}
        detail = {"result": {"jobOpening": {
            "jobOpeningShareUrl": "https://sensorup.bamboohr.com/careers/46",
            "jobOpeningName": "Engineer", "jobOpeningStatus": "Open", "departmentLabel": "Engineering",
            "atsLocation": {"city": "Remote", "state": "Texas", "country": "United States"},
            "datePosted": "2026-04-20", "description": "Build systems.",
        }}}
        session = Session([Response(listing), Response(detail)])
        target = next(t for t in load_target_companies() if t.name == "SensorUp")
        jobs = bamboohr.fetch_jobs(session, target)
        self.assertEqual([(job.job_id, job.url) for job in jobs], [("46", "https://sensorup.bamboohr.com/careers/46")])
        self.assertEqual(jobs[0].location, "Remote, Texas, United States")

    def test_12b_bamboohr_complete_collection_exceeds_detail_enrichment_budget(self):
        target = next(
            item
            for item in load_target_companies(apply_reliability_repairs=True)
            if item.name == "Berkshire Grey"
        )
        summaries = [
            {
                "id": str(index),
                "jobOpeningName": f"Engineer {index}",
                "departmentLabel": "Engineering",
                "atsLocation": {"city": "Bedford", "state": "Massachusetts"},
            }
            for index in range(1, 23)
        ]
        details = [
            Response(
                {
                    "result": {
                        "jobOpening": {
                            **summary,
                            "jobOpeningShareUrl": (
                                "https://berkshiregrey.bamboohr.com/careers/"
                                + summary["id"]
                            ),
                            "jobOpeningStatus": "Open",
                        }
                    }
                }
            )
            for summary in summaries[: bamboohr.MAX_DETAIL_REQUESTS]
        ]
        session = Session(
            [
                Response(
                    {"meta": {"totalCount": len(summaries)}, "result": summaries}
                ),
                *details,
            ]
        )

        jobs = bamboohr.fetch_jobs(session, target)
        metadata = source_scan_metadata(session)

        self.assertEqual(len(jobs), 22)
        self.assertEqual(metadata["detail_requests"], bamboohr.MAX_DETAIL_REQUESTS)
        self.assertFalse(metadata["detail_requests_coupled"])
        self.assertTrue(metadata["scan_complete"])
        self.assertTrue(metadata["complete_collection_response"])
        self.assertEqual(jobs[-1].url, "https://berkshiregrey.bamboohr.com/careers/22")

    def test_12c_bamboohr_unenriched_malformed_summary_fails_closed(self):
        target = CompanyTarget.from_dict(
            {
                "name": "Example",
                "platform": "bamboohr",
                "slug": "example",
                "listing_url": "https://example.bamboohr.com/careers/list",
                "allowed_apply_hosts": ["example.bamboohr.com"],
                "max_pages": 1,
                "max_jobs": 1,
            }
        )
        summaries = [
            {"id": "1", "jobOpeningName": "Engineer"},
            {"id": "2", "jobOpeningName": ""},
        ]
        detail = {
            "result": {
                "jobOpening": {
                    **summaries[0],
                    "jobOpeningShareUrl": "https://example.bamboohr.com/careers/1",
                    "jobOpeningStatus": "Open",
                }
            }
        }

        with self.assertRaisesRegex(AdapterError, "missing its title"):
            bamboohr.fetch_jobs(
                Session(
                    [
                        Response(
                            {"meta": {"totalCount": 2}, "result": summaries}
                        ),
                        Response(detail),
                    ]
                ),
                target,
            )

    def test_13_startdate_sends_only_public_origin_and_builds_stable_route(self):
        item = {
            "id": 3088, "name": {"en": "Mechanic"}, "summary": {"en": "Trican role"},
            "description": {"en": "Trican Well Service"}, "start_date": "2026-07-23T14:49:00.000Z",
            "is_internal": False, "status": "active", "requisition_number": "",
            "location": {"city": "Calgary", "province": "AB"},
            "category_division": [{"name": {"en": "Trican Well Service"}}],
            "category_display": [{"name": {"en": "Trades"}}],
        }
        session = Session([Response([item])])
        target = next(t for t in load_target_companies() if t.name == "Trican Well Service")
        jobs = startdate.fetch_jobs(session, target)
        self.assertEqual(jobs[0].url, "https://tricanwellservice.startdate.ca/#/career/info/job-list/3088?language=en")
        headers = session.calls[0][1]["headers"]
        self.assertEqual(headers["Origin"], "https://tricanwellservice.startdate.ca")
        self.assertNotIn("Cookie", headers)

    def test_14_startdate_and_ukg_reject_mixed_per_job_attribution(self):
        target = next(t for t in load_target_companies() if t.name == "Trican Well Service")
        mixed = {
            "id": 1, "name": {"en": "Other role"}, "summary": {"en": "Other employer"},
            "description": {"en": "Other employer"}, "category_division": [{"name": {"en": "Other"}}],
        }
        with self.assertRaisesRegex(AdapterError, "mixed or ambiguous"):
            startdate.fetch_jobs(Session([Response([mixed])]), target)
        ukg_target = next(t for t in load_target_companies() if t.name == "Pason Systems")
        self.assertTrue(ukg_pro._has_exact_job_attribution({"BriefDescription": "A Pason Systems role"}, ukg_target))
        self.assertFalse(ukg_pro._has_exact_job_attribution({"BriefDescription": "An IWS role"}, ukg_target))


if __name__ == "__main__":
    unittest.main()
