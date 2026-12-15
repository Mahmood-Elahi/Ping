from __future__ import annotations

import unittest


from src.scraper.company_careers.adapters import workday
from src.scraper.company_careers.models import AdapterError, CompanyTarget


TARGET_FACET = "daccab9f1d25018677ebcc363457460e"


class JsonResponse:
    def __init__(self, payload: dict, status_code: int = 200) -> None:
        self.payload = payload
        self.status_code = status_code

    def json(self) -> dict:
        return self.payload


class WorkdayExactFacetTests(unittest.TestCase):
    @staticmethod
    def target(**changes: object) -> CompanyTarget:
        values: dict[str, object] = {
            "name": "Target Tech",
            "platform": "workday",
            "tenant": "target",
            "wd_subdomain": "wd5",
            "site_id": "targetcareers",
            "applied_facets": {"jobFamilyGroup": [TARGET_FACET]},
            "max_pages": 1,
        }
        values.update(changes)
        return CompanyTarget(**values)  # type: ignore[arg-type]

    @staticmethod
    def payload(*, total: int = 1, count: int = 1, facet: str = TARGET_FACET) -> dict:
        return {
            "total": total,
            "facets": [
                {
                    "facetParameter": "jobFamilyGroup",
                    "values": [{"id": facet, "count": count}],
                }
            ],
            "jobPostings": [
                {
                    "title": "Software Engineer",
                    "externalPath": "/job/Minneapolis-MN/Software-Engineer_R0001",
                    "bulletFields": ["R0001"],
                    "locationsText": "Minneapolis, MN",
                    "postedOn": "Posted Today",
                }
            ],
        }

    def test_exact_facet_is_sent_and_corroborated(self) -> None:
        class Session:
            def __init__(self, payload: dict) -> None:
                self.payload = payload
                self.calls: list[dict] = []

            def post(self, _url: str, *, json: dict, **_kwargs: object) -> JsonResponse:
                self.calls.append(json)
                return JsonResponse(self.payload)

        session = Session(self.payload())
        jobs = workday.fetch_jobs(session, self.target(), 5)  # type: ignore[arg-type]
        self.assertEqual(1, len(jobs))
        self.assertEqual({"jobFamilyGroup": [TARGET_FACET]}, session.calls[0]["appliedFacets"])
        self.assertEqual("R0001", jobs[0].job_id)
        self.assertEqual("Target Tech", jobs[0].company)

    def test_unrecognized_or_ignored_facet_fails_closed(self) -> None:
        class Session:
            def __init__(self, payload: dict) -> None:
                self.payload = payload

            def post(self, *_args: object, **_kwargs: object) -> JsonResponse:
                return JsonResponse(self.payload)

        for payload in (
            self.payload(total=2, count=1),
            self.payload(facet="different"),
            {"total": 1, "facets": [], "jobPostings": []},
        ):
            with self.subTest(payload=payload):
                with self.assertRaises(AdapterError):
                    workday.fetch_jobs(Session(payload), self.target(), 5)  # type: ignore[arg-type]

    def test_filtered_request_has_no_unfiltered_fallback(self) -> None:
        class Session:
            def __init__(self) -> None:
                self.calls = 0

            def post(self, *_args: object, **_kwargs: object) -> JsonResponse:
                self.calls += 1
                return JsonResponse({}, status_code=500)

        session = Session()
        with self.assertRaisesRegex(AdapterError, "Workday HTTP 500"):
            workday.fetch_jobs(session, self.target(), 5)  # type: ignore[arg-type]
        self.assertEqual(1, session.calls)

    def test_only_one_safe_exact_facet_value_is_accepted(self) -> None:
        invalid = (
            {"one": ["a"], "two": ["b"]},
            {"jobFamilyGroup": ["a", "b"]},
            {"job family": ["a"]},
            {"jobFamilyGroup": ["../unsafe"]},
        )
        for facets in invalid:
            with self.subTest(facets=facets):
                with self.assertRaisesRegex(AdapterError, "applied_facets"):
                    workday.fetch_jobs(object(), self.target(applied_facets=facets), 5)  # type: ignore[arg-type]


if __name__ == "__main__":
    unittest.main()
