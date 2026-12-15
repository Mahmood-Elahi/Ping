from __future__ import annotations

import json
import unittest
from unittest.mock import patch


from src.scraper.company_careers.adapters import hawksearch_v2, smartrecruiters
from src.scraper.company_careers.models import (
    AdapterError,
    CompanyTarget,
    source_scan_metadata,
)


class Response:
    def __init__(self, value, *, status=200, url="https://jobs.test"):
        self.status_code = status
        self.url = url
        self._value = value
        self.text = json.dumps(value) if isinstance(value, (dict, list)) else str(value)
        self.content = self.text.encode("utf-8")
        self.headers = {
            "content-type": (
                "application/json; charset=utf-8"
                if isinstance(value, (dict, list))
                else "text/html"
            )
        }

    def json(self):
        if isinstance(self._value, Exception):
            raise self._value
        if isinstance(self._value, (dict, list)):
            return self._value
        return json.loads(self.text)


class Session:
    def __init__(self, responses):
        self.responses = list(responses)
        self.calls = []

    def get(self, url, **kwargs):
        self.calls.append(("get", url, kwargs))
        if not self.responses:
            raise AssertionError("Unexpected request")
        return self.responses.pop(0)

    def post(self, url, **kwargs):
        self.calls.append(("post", url, kwargs))
        if not self.responses:
            raise AssertionError("Unexpected request")
        return self.responses.pop(0)


def smartrecruiters_target(**overrides):
    values = {
        "name": "Example Group",
        "platform": "smartrecruiters",
        "slug": "ExampleGroup",
        "careers_url": "https://careers.example.com/jobs",
        "endpoint_url": (
            "https://api.smartrecruiters.com/v1/companies/ExampleGroup/postings"
        ),
        "endpoint_variant": "companies_postings_v1",
        "identity_regex": r"^Example Group$",
        "allowed_apply_hosts": ["jobs.smartrecruiters.com"],
        "page_size": 1,
        "max_pages": 1,
        "max_jobs": 1,
    }
    values.update(overrides)
    return CompanyTarget.from_dict(values)


def smartrecruiters_item(job_id="744000142609254", *, company="Example Group"):
    return {
        "id": job_id,
        "name": "Software Engineering Intern",
        "refNumber": "REF123",
        "company": {"identifier": "ExampleGroup", "name": company},
        "releasedDate": "2026-08-10T10:43:36.683Z",
        "location": {"fullLocation": "Calgary, AB, Canada"},
        "department": {"id": "engineering", "label": "Engineering"},
        "function": {"id": "it", "label": "Information Technology"},
        "ref": (
            "https://api.smartrecruiters.com/v1/companies/ExampleGroup/postings/"
            + job_id
        ),
    }


def smartrecruiters_listing(job_id="744000142609254", *, total=1, offset=0):
    return Response(
        {
            "offset": offset,
            "limit": 1,
            "totalFound": total,
            "content": [smartrecruiters_item(job_id)],
        }
    )


def smartrecruiters_detail(
    job_id="744000142609254", *, company="Example Group", apply_host="jobs.smartrecruiters.com"
):
    item = smartrecruiters_item(job_id, company=company)
    item.update(
        {
            "applyUrl": (
                f"https://{apply_host}/ExampleGroup/{job_id}-software-engineering-intern"
                "?oga=true"
            ),
            "jobAd": {
                "sections": {
                    "jobDescription": {
                        "title": "Job Description",
                        "text": "<p>Build reliable software.</p>",
                    }
                }
            },
        }
    )
    return Response(item)


def hawk_target(**overrides):
    values = {
        "name": "Example Mobility",
        "platform": "hawksearch_v2",
        "careers_url": "https://careers.example.com/jobs/search",
        "endpoint_url": "https://example.searchapi-na.hawksearch.com/api/v2/search/",
        "endpoint_variant": "hawksearch_v2_search",
        "client_guid": "28fad22cfe584b879917858203dd97ce",
        "identity_regex": r"\bExample Mobility\b",
        "locale": "en",
        "allowed_source_hosts": [
            "careers.example.com",
            "example.searchapi-na.hawksearch.com",
        ],
        "allowed_apply_hosts": ["example.wd5.myworkdayjobs.com"],
        "page_size": 1,
        "max_pages": 1,
        "max_jobs": 1,
    }
    values.update(overrides)
    return CompanyTarget.from_dict(values)


def hawk_identity():
    return Response(
        """
        <html><title>Example Mobility careers</title><body>
        Example Mobility
        28fad22cfe584b879917858203dd97ce
        https://example.searchapi-na.hawksearch.com/api/v2/search/
        </body></html>
        """,
        url="https://careers.example.com/jobs/search",
    )


def hawk_result(
    job_id="J000702285",
    *,
    doc_id=None,
    apply_host="example.wd5.myworkdayjobs.com",
):
    return {
        "DocId": doc_id or job_id,
        "Document": {
            "jobrequisitionid": [job_id],
            "title": ["Embedded Software Intern"],
            "location": ["Troy, Michigan, United States"],
            "primarylocation": ["Troy, Michigan, United States"],
            "link": [f"https://careers.example.com/jobs/search/open-positions/{job_id}"],
            "externalapplyurl": [
                f"https://{apply_host}/CAREERS/job/Troy/Embedded-Software-Intern_{job_id}/apply"
            ],
            "created_moment": ["2026-08-07T05:32:27.200-07:00"],
            "category": ["Engineering"],
            "jobfamily": ["Software Engineering"],
            "jobdescription": ["<p>Develop embedded software.</p>"],
        },
    }


def hawk_page(
    job_id="J000702285",
    *,
    total=1,
    page=1,
    pages=None,
    max_per_page=1,
    doc_id=None,
    apply_host=None,
):
    expected_pages = (
        (total + max_per_page - 1) // max_per_page if pages is None else pages
    )
    kwargs = {"doc_id": doc_id}
    if apply_host is not None:
        kwargs["apply_host"] = apply_host
    return Response(
        {
            "Results": [hawk_result(job_id, **kwargs)],
            "Pagination": {
                "NofResults": total,
                "CurrentPage": page,
                "MaxPerPage": max_per_page,
                "NofPages": expected_pages,
            },
        }
    )


class SmartRecruitersAdapterTests(unittest.TestCase):
    def test_normalizes_stable_identity_location_detail_and_apply_contract(self):
        session = Session([smartrecruiters_listing(), smartrecruiters_detail()])
        jobs = smartrecruiters.fetch_jobs(
            session,
            smartrecruiters_target(selective_detail_enrichment=True),
        )

        self.assertEqual(len(jobs), 1)
        job = jobs[0]
        self.assertEqual(job.job_id, "744000142609254")
        self.assertEqual(job.title, "Software Engineering Intern")
        self.assertEqual(job.location, "Calgary, AB, Canada")
        self.assertEqual(job.updated_at, "2026-08-10")
        self.assertEqual(job.departments, ["Engineering", "Information Technology"])
        self.assertIn(job.job_id, job.url)
        self.assertEqual(job.raw_metadata["detail_url"], job.url)
        self.assertIn(job.job_id, job.raw_metadata["api_detail_url"])
        self.assertEqual(session.calls[0][2]["params"], {"limit": 1, "offset": 0})
        metadata = source_scan_metadata(session)
        self.assertTrue(metadata["scan_complete"])
        self.assertEqual(metadata["scan_completeness_reason"], "reported_total_reached")
        self.assertEqual(metadata["total_available"], 1)
        self.assertEqual((metadata["pages_requested"], metadata["pages_completed"]), (1, 1))
        self.assertEqual(metadata["source_identity_status"], "validated")

    def test_invalid_detail_is_rejected_without_invalidating_inventory(self):
        crossed = smartrecruiters.fetch_jobs(
            Session([smartrecruiters_listing(), smartrecruiters_detail(company="Other")]),
            smartrecruiters_target(selective_detail_enrichment=True),
        )
        unofficial = smartrecruiters.fetch_jobs(
            Session(
                [
                    smartrecruiters_listing(),
                    smartrecruiters_detail(apply_host="evil.test"),
                ]
            ),
            smartrecruiters_target(selective_detail_enrichment=True),
        )
        for result in (crossed, unofficial):
            self.assertEqual(result.jobs, [])
            self.assertEqual(len(result.inventory_items), 1)
            self.assertEqual(result.item_failures[0].outcome, "rejected")
            self.assertFalse(result.item_failures[0].retryable)
            self.assertTrue(result.scan["scan_complete"])

    @patch.object(smartrecruiters.time, "sleep", return_value=None)
    def test_total_change_restarts_once_without_union(self, _sleep):
        first_id = "744000142609254"
        second_id = "744000142609255"
        responses = [
            smartrecruiters_listing(first_id, total=2, offset=0),
            smartrecruiters_listing(second_id, total=3, offset=1),
            smartrecruiters_listing(first_id, total=2, offset=0),
            smartrecruiters_listing(second_id, total=2, offset=1),
        ]
        session = Session(responses)
        jobs = smartrecruiters.fetch_jobs(
            session,
            smartrecruiters_target(max_pages=2, max_jobs=2),
        )
        metadata = source_scan_metadata(session)
        self.assertEqual([job.job_id for job in jobs], [first_id, second_id])
        self.assertTrue(metadata["scan_complete"])
        self.assertTrue(metadata["stabilized_after_collection_retry"])
        self.assertEqual(metadata["collection_restart_count"], 1)

    def test_result_cap_remains_intentionally_incomplete(self):
        session = Session(
            [smartrecruiters_listing(total=2), smartrecruiters_detail()]
        )

        jobs = smartrecruiters.fetch_jobs(
            session, smartrecruiters_target(max_pages=2, max_jobs=1)
        )

        self.assertEqual(len(jobs), 1)
        metadata = source_scan_metadata(session)
        self.assertFalse(metadata["scan_complete"])
        self.assertTrue(metadata["safety_limit_reached"])
        self.assertEqual(metadata["stop_reason"], "maximum_results_reached")
        self.assertEqual(metadata["total_available"], 2)
        self.assertEqual(len(session.calls), 1)

    @patch.object(smartrecruiters.time, "sleep", return_value=None)
    def test_repeated_pagination_id_twice_stays_incomplete(self, _sleep):
        job_id = "744000142609254"
        session = Session(
            [
                smartrecruiters_listing(job_id, total=2, offset=0),
                smartrecruiters_listing(job_id, total=2, offset=1),
                smartrecruiters_listing(job_id, total=2, offset=0),
                smartrecruiters_listing(job_id, total=2, offset=1),
            ]
        )

        jobs = smartrecruiters.fetch_jobs(
            session, smartrecruiters_target(max_pages=2, max_jobs=2)
        )

        metadata = source_scan_metadata(session)
        self.assertEqual([job.job_id for job in jobs], [job_id])
        self.assertFalse(metadata["scan_complete"])
        self.assertEqual(metadata["collection_restart_count"], 1)
        self.assertTrue(metadata["collection_retry_exhausted"])
        self.assertEqual(metadata["stop_reason"], "collection_changed_during_scan")

    def test_captcha_shape_and_invalid_limits_fail_without_fallback(self):
        with self.assertRaisesRegex(AdapterError, "CAPTCHA"):
            smartrecruiters.fetch_jobs(
                Session([Response("verify you are human CAPTCHA")]),
                smartrecruiters_target(),
            )
        with self.assertRaisesRegex(AdapterError, "max_pages"):
            smartrecruiters.fetch_jobs(
                Session([]),
                smartrecruiters_target(max_pages=smartrecruiters.MAX_PAGES + 1),
            )


class HawkSearchV2AdapterTests(unittest.TestCase):
    def test_normalizes_correlated_identity_detail_and_apply_urls(self):
        session = Session([hawk_identity(), hawk_page()])
        jobs = hawksearch_v2.fetch_jobs(session, hawk_target())

        self.assertEqual(len(jobs), 1)
        job = jobs[0]
        self.assertEqual(job.job_id, "J000702285")
        self.assertEqual(job.title, "Embedded Software Intern")
        self.assertEqual(job.location, "Troy, Michigan, United States")
        self.assertEqual(job.updated_at, "2026-08-07")
        self.assertIn(job.job_id, job.url)
        self.assertIn(job.job_id, job.raw_metadata["detail_url"])
        call = session.calls[1]
        self.assertEqual(call[0], "post")
        self.assertEqual(call[2]["json"]["PageNo"], 1)
        self.assertEqual(call[2]["json"]["MaxPerPage"], 1)
        self.assertIsNone(call[2]["json"]["ClientData"]["VisitId"])

    def test_doc_identity_and_apply_host_mismatches_fail_closed(self):
        with self.assertRaisesRegex(AdapterError, "DocId"):
            hawksearch_v2.fetch_jobs(
                Session([hawk_identity(), hawk_page(doc_id="J999999999")]), hawk_target()
            )
        with self.assertRaisesRegex(AdapterError, "official job-specific apply"):
            hawksearch_v2.fetch_jobs(
                Session([hawk_identity(), hawk_page(apply_host="evil.test")]), hawk_target()
            )

    @patch.object(hawksearch_v2.time, "sleep", return_value=None)
    def test_pagination_bounds_must_remain_stable(self, _sleep):
        responses = [
            hawk_identity(),
            hawk_page("J000702285", total=2, page=1, pages=2),
            hawk_page("J000702286", total=3, page=2, pages=3),
        ]
        with self.assertRaisesRegex(AdapterError, "bounds changed"):
            hawksearch_v2.fetch_jobs(
                Session(responses), hawk_target(max_pages=2, max_jobs=2)
            )

    def test_captcha_shape_and_unreviewed_endpoint_fail_closed(self):
        with self.assertRaisesRegex(AdapterError, "CAPTCHA"):
            hawksearch_v2.fetch_jobs(
                Session(
                    [
                        Response(
                            "access denied CAPTCHA",
                            url="https://careers.example.com/jobs/search",
                        )
                    ]
                ),
                hawk_target(),
            )
        with self.assertRaisesRegex(AdapterError, "v2 search endpoint"):
            hawksearch_v2.fetch_jobs(
                Session([]), hawk_target(endpoint_url="https://evil.test/api/v2/search/")
            )

    @patch.object(hawksearch_v2.time, "sleep", return_value=None)
    def test_server_selected_page_size_is_used_for_page_number_pagination(
        self, _sleep
    ):
        session = Session(
            [
                hawk_identity(),
                hawk_page("J000702285", total=2, page=1, pages=2),
                hawk_page("J000702286", total=2, page=2, pages=2),
            ]
        )
        jobs = hawksearch_v2.fetch_jobs(
            session, hawk_target(page_size=2, max_pages=1, max_jobs=1)
        )
        metadata = source_scan_metadata(session)

        self.assertEqual(len(jobs), 2)
        self.assertEqual([call[2]["json"]["PageNo"] for call in session.calls[1:]], [1, 2])
        self.assertEqual(metadata["requested_page_size"], 2)
        self.assertEqual(metadata["effective_server_page_size"], 1)
        self.assertTrue(metadata["page_size_was_clamped"])

    def test_server_reported_upward_page_size_is_accepted(self):
        session = Session(
            [hawk_identity(), hawk_page(max_per_page=2)]
        )
        jobs = hawksearch_v2.fetch_jobs(session, hawk_target(page_size=1))

        self.assertEqual(len(jobs), 1)
        self.assertEqual(
            source_scan_metadata(session)["effective_server_page_size"], 2
        )
        self.assertTrue(
            source_scan_metadata(session)["page_size_was_expanded"]
        )

    def test_oversized_page_size_request_fails_before_transport(self):
        session = Session([])
        with self.assertRaisesRegex(AdapterError, "page_size"):
            hawksearch_v2.fetch_jobs(session, hawk_target(page_size=101))
        self.assertEqual(session.calls, [])


if __name__ == "__main__":
    unittest.main()
