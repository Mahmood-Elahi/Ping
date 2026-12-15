from __future__ import annotations

import json
import unittest


from src.scraper.company_careers.adapters import ashby
from src.scraper.company_careers.models import AdapterError, CompanyTarget


class FakeResponse:
    status_code = 200

    def __init__(self, payload: object) -> None:
        self.payload = payload
        self.text = json.dumps(payload)

    def json(self) -> object:
        return self.payload


class FakeSession:
    def __init__(self, payload: object) -> None:
        self.payload = payload

    def get(self, *_args: object, **_kwargs: object) -> FakeResponse:
        return FakeResponse(self.payload)


class SoftwareExpansionV1BatchAAdapterTests(unittest.TestCase):
    def test_11_ashby_bounds_and_prioritizes_late_student_roles(self):
        payload = {"jobs": [
            {
                "id": f"id-{index}",
                "title": (
                    "Software Engineering Intern"
                    if index == 24 else f"Software Engineer {index}"
                ),
                "location": "San Francisco, California",
                "jobUrl": f"https://jobs.ashbyhq.com/example/id-{index}",
                "publishedDate": "2026-08-14",
            }
            for index in range(25)
        ]}
        session = FakeSession(payload)
        target = CompanyTarget(
            name="Example", platform="ashby", slug="example", max_jobs=2,
            max_response_bytes=100_000, allowed_apply_hosts=["jobs.ashbyhq.com"],
        )
        jobs = ashby.fetch_jobs(session, target)
        self.assertEqual([job.job_id for job in jobs], ["id-24", "id-0"])
        self.assertEqual(session.ashby_pagination["candidate_jobs"], 1)
        self.assertEqual(session.ashby_pagination["jobs_returned"], 25)

    def test_12_ashby_rejects_cross_board_urls_and_unbounded_results(self):
        payload = {"jobs": [{
            "id": "one", "title": "Engineer", "location": "Remote",
            "jobUrl": "https://jobs.ashbyhq.com/other/one",
        }]}
        target = CompanyTarget(
            name="Example", platform="ashby", slug="example", max_jobs=20,
            allowed_apply_hosts=["jobs.ashbyhq.com"],
        )
        with self.assertRaisesRegex(AdapterError, "exact board-owned"):
            ashby.fetch_jobs(FakeSession(payload), target)
        with self.assertRaisesRegex(AdapterError, "cannot exceed"):
            ashby.fetch_jobs(FakeSession({"jobs": []}), CompanyTarget(
                name="Example", platform="ashby", slug="example",
                max_jobs=ashby.MAX_RESULTS + 1,
                allowed_apply_hosts=["jobs.ashbyhq.com"],
            ))


if __name__ == "__main__":
    unittest.main()
