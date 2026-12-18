from __future__ import annotations

import json
import unittest
from unittest.mock import patch

import requests

from src.scraper.company_careers.adapters import beesite, embedded_data, mcloud_cws
from src.scraper.company_careers.models import AdapterError, AdapterResult, CompanyTarget


class Response:
    def __init__(self, body: str, *, url: str, content_type: str) -> None:
        self.status_code = 200
        self.url = url
        self.content = body.encode("utf-8")
        self.text = body
        self.headers = {"content-type": content_type}
        self.history: list[object] = []


class BeeSiteAdapterTests(unittest.TestCase):
    @staticmethod
    def target(**changes: object) -> CompanyTarget:
        values: dict[str, object] = {
            "name": "Porsche",
            "platform": "beesite",
            "endpoint_url": "https://api.example.com/search/",
            "endpoint_variant": "gjb_search_v1",
            "locale": "en",
            "job_attribution_regex": r"^Porsche",
            "allowed_source_hosts": ["api.example.com"],
            "allowed_apply_hosts": ["jobs.example.com"],
            "page_size": 1,
            "max_pages": 2,
            "max_jobs": 2,
        }
        values.update(changes)
        return CompanyTarget(**values)

    @staticmethod
    def payload(identifier: int, organization: str = "Porsche AG") -> dict:
        return {
            "MatchedObjectId": str(identifier),
            "MatchedObjectDescriptor": {
                "ID": str(identifier),
                "PositionID": f"J{identifier}",
                "PositionTitle": f"Intern {identifier}",
                "PositionURI": f"https://jobs.example.com/job/{identifier}",
                "PublicationStartDate": "2026-08-11",
                "ParentOrganizationName": organization,
                "OrganizationName": "Porsche Test",
                "PositionLocation": [
                    {"CityName": "Atlanta", "CountryName": "United States"}
                ],
            },
        }

    def test_two_pages_normalize_stable_ids(self) -> None:
        parent = self

        class Session:
            def get(self, url: str, **kwargs: object) -> Response:
                data = json.loads(kwargs["params"]["data"])  # type: ignore[index]
                identifier = int(data["SearchParameters"]["FirstItem"])
                body = {
                    "LanguageCode": "EN",
                    "SearchResult": {
                        "SearchResultCount": 1,
                        "SearchResultCountAll": 2,
                        "SearchResultItems": [parent.payload(identifier)],
                        "UserArea": {},
                    },
                }
                url = requests.Request("GET", url, params=kwargs.get("params")).prepare().url
                return Response(json.dumps(body), url=url, content_type="application/json")

        session = Session()
        jobs = beesite.fetch_jobs(session, self.target(), 5)  # type: ignore[arg-type]
        self.assertEqual(2, len(jobs))
        self.assertEqual(2, len({job.job_id for job in jobs}))
        self.assertEqual("Atlanta, United States", jobs[0].location)
        self.assertEqual(2, session.beesite_pagination["pages_fetched"])  # type: ignore[attr-defined]

    @patch.object(beesite.time, "sleep", return_value=None)
    def test_server_clamp_advances_by_observed_rows(self, _sleep: object) -> None:
        parent = self

        class Session:
            def __init__(self) -> None:
                self.first_items: list[int] = []

            def get(self, url: str, **kwargs: object) -> Response:
                data = json.loads(kwargs["params"]["data"])  # type: ignore[index]
                first_item = int(data["SearchParameters"]["FirstItem"])
                self.first_items.append(first_item)
                items = [
                    parent.payload(identifier)
                    for identifier in range(first_item, first_item + 15)
                ]
                body = {
                    "LanguageCode": "EN",
                    "SearchResult": {
                        "SearchResultCount": len(items),
                        "SearchResultCountAll": 30,
                        "SearchResultItems": items,
                        "UserArea": {},
                    },
                }
                url = requests.Request("GET", url, params=kwargs.get("params")).prepare().url
                return Response(json.dumps(body), url=url, content_type="application/json")

        session = Session()
        jobs = beesite.fetch_jobs(
            session,
            self.target(page_size=20, max_pages=2, max_jobs=20),
            5,
        )  # type: ignore[arg-type]

        self.assertEqual(len(jobs), 30)
        self.assertEqual(session.first_items, [1, 16])
        self.assertEqual(session.beesite_pagination["effective_server_page_size"], 15)  # type: ignore[attr-defined]
        self.assertTrue(session.beesite_pagination["page_size_was_clamped"])  # type: ignore[attr-defined]

    @patch.object(beesite.time, "sleep", return_value=None)
    def test_server_expansion_advances_without_overlap(self, _sleep: object) -> None:
        parent = self

        class Session:
            def __init__(self) -> None:
                self.first_items: list[int] = []

            def get(self, url: str, **kwargs: object) -> Response:
                data = json.loads(kwargs["params"]["data"])  # type: ignore[index]
                first_item = int(data["SearchParameters"]["FirstItem"])
                self.first_items.append(first_item)
                items = [parent.payload(first_item), parent.payload(first_item + 1)]
                body = {
                    "LanguageCode": "EN",
                    "SearchResult": {
                        "SearchResultCount": 2,
                        "SearchResultCountAll": 4,
                        "SearchResultItems": items,
                        "UserArea": {},
                    },
                }
                url = requests.Request("GET", url, params=kwargs.get("params")).prepare().url
                return Response(json.dumps(body), url=url, content_type="application/json")

        session = Session()
        jobs = beesite.fetch_jobs(
            session,
            self.target(page_size=1, max_pages=2, max_jobs=2),
            5,
        )  # type: ignore[arg-type]

        self.assertEqual(len(jobs), 4)
        self.assertEqual(session.first_items, [1, 3])
        self.assertTrue(session.beesite_pagination["page_size_was_expanded"])  # type: ignore[attr-defined]

    def test_attribution_mismatch_fails_closed(self) -> None:
        body = {
            "LanguageCode": "EN",
            "SearchResult": {
                "SearchResultCount": 1,
                "SearchResultCountAll": 1,
                "SearchResultItems": [self.payload(1, "Unrelated Company")],
                "UserArea": {},
            },
        }

        class Session:
            def get(self, url: str, **kwargs: object) -> Response:
                url = requests.Request("GET", url, params=kwargs.get("params")).prepare().url
                return Response(json.dumps(body), url=url, content_type="application/json")

        with self.assertRaisesRegex(AdapterError, "exact source attribution"):
            beesite.fetch_jobs(Session(), self.target(max_pages=1, max_jobs=1), 5)  # type: ignore[arg-type]


class PublicJsonEndpointTests(unittest.TestCase):
    @staticmethod
    def target(**changes: object) -> CompanyTarget:
        values: dict[str, object] = {
            "name": "Continental",
            "platform": "javascript_embedded_data",
            "listing_url": "https://jobs.example.com/api?page=1",
            "pagination_url_template": "https://jobs.example.com/api?page={page}",
            "endpoint_variant": "public_json_endpoint",
            "embedded_json_path": "result.list",
            "id_field": "uuid",
            "title_field": "title",
            "location_fields": ["city", "country", "mode"],
            "url_field": "url",
            "job_attribution_field": "client",
            "job_attribution_regex": r"^continental$",
            "allowed_source_hosts": ["jobs.example.com"],
            "allowed_apply_hosts": ["jobs.example.com"],
            "max_pages": 1,
            "max_jobs": 2,
        }
        values.update(changes)
        return CompanyTarget(**values)

    def test_direct_json_combines_reviewed_location_fields(self) -> None:
        body = {
            "result": {
                "list": [
                    {
                        "uuid": "stable-1",
                        "title": "Engineering Intern",
                        "city": "Fort Mill",
                        "country": "United States",
                        "mode": "Hybrid Job",
                        "url": "https://jobs.example.com/job/stable-1",
                        "client": "continental",
                    }
                ]
            }
        }

        class Session:
            def get(self, url: str, **_kwargs: object) -> Response:
                return Response(json.dumps(body), url=url, content_type="application/json")

        jobs = embedded_data.fetch_jobs(Session(), self.target(), 5)  # type: ignore[arg-type]
        self.assertEqual(1, len(jobs))
        self.assertEqual("Fort Mill | United States | Hybrid Job", jobs[0].location)

    def test_direct_json_requires_every_row_to_match_attribution(self) -> None:
        body = {
            "result": {
                "list": [
                    {
                        "uuid": "stable-1",
                        "title": "Role",
                        "url": "https://jobs.example.com/job/stable-1",
                        "client": "other",
                    }
                ]
            }
        }

        class Session:
            def get(self, url: str, **_kwargs: object) -> Response:
                return Response(json.dumps(body), url=url, content_type="application/json")

        with self.assertRaisesRegex(AdapterError, "exact source attribution"):
            embedded_data.fetch_jobs(Session(), self.target(), 5)  # type: ignore[arg-type]


def _search_url(url, kwargs):
    return requests.Request("GET", url, params=kwargs["params"]).prepare().url


class MCloudAdapterTests(unittest.TestCase):
    @staticmethod
    def target(**changes: object) -> CompanyTarget:
        values: dict[str, object] = {
            "name": "Stellantis",
            "platform": "mcloud_cws",
            "careers_url": "https://careers.example.com/",
            "endpoint_url": "https://api.example.com/api/job/search",
            "endpoint_variant": "google_jobs_v1",
            "organization_id": "companies/16115603-6c1b-4c45-b544-238a4e6c51b3",
            "identity_regex": r"Stellantis",
            "job_attribution_regex": r"FCA|Stellantis",
            "allowed_source_hosts": ["api.example.com"],
            "allowed_apply_hosts": ["careers.example.com"],
            "page_size": 1,
            "max_pages": 1,
            "max_jobs": 1,
        }
        values.update(changes)
        return CompanyTarget(**values)

    @staticmethod
    def identity(organization: str, *, ats_hosts: tuple[str, ...] = ()) -> str:
        config = {
            "org": organization,
            "api": "https://api.example.com/api/",
            "job_detail_path": "/job",
        }
        if ats_hosts:
            config["ATS_params"] = json.dumps(
                {"CONFIG": [{"ATS_HOST_NAME": host} for host in ats_hosts]}
            )
        return f"<html><title>Stellantis Careers</title><script>var cws_opts = {json.dumps(config)};</script></html>"

    @staticmethod
    def search(
        *,
        job_url: str = "https://careers.example.com/job/123/manufacturing-intern/",
        reference: str = "2026-123",
    ) -> str:
        return json.dumps(
            {
                "totalHits": 1,
                "searchResults": [
                    {
                        "job": {
                            "id": 123,
                            "title": "Manufacturing Intern",
                            "company_name": "FCA",
                            "brand": "FCA Group",
                            "ref": reference,
                            "primary_city": "Windsor",
                            "primary_state": "ON",
                            "primary_country": "CA",
                            "primary_category": "Manufacturing",
                            "open_date": "2026-08-11T00:00:00",
                            "url": job_url,
                        }
                    }
                ],
            }
        )

    @staticmethod
    def search_page(job_ids: tuple[int, ...], *, total: int) -> str:
        return json.dumps(
            {
                "totalHits": total,
                "searchResults": [
                    {
                        "job": {
                            "id": job_id,
                            "title": f"Stellantis Role {job_id}",
                            "company_name": "FCA",
                            "brand": "Stellantis",
                            "ref": f"2026-{job_id}",
                            "primary_city": "Windsor",
                            "primary_state": "ON",
                            "primary_country": "CA",
                            "url": (
                                "https://careers.example.com/"
                                f"job/{job_id}/stellantis-role-{job_id}/"
                            ),
                        }
                    }
                    for job_id in job_ids
                ],
            }
        )

    def test_official_binding_is_verified_before_search(self) -> None:
        parent = self
        organization = str(self.target().organization_id)

        class Session:
            def __init__(self) -> None:
                self.calls: list[str] = []

            def get(self, url: str, **kwargs: object) -> Response:
                self.calls.append(url)
                if "careers.example.com" in url:
                    return Response(parent.identity(organization), url=url, content_type="text/html")
                return Response(parent.search(), url=_search_url(url, kwargs), content_type="application/json")

        session = Session()
        jobs = mcloud_cws.fetch_jobs(session, self.target(), 5)  # type: ignore[arg-type]
        self.assertIsInstance(jobs, AdapterResult)
        self.assertEqual(jobs.scan, session.mcloud_cws_pagination)  # type: ignore[attr-defined]
        self.assertEqual(1, len(jobs))
        self.assertEqual(["https://careers.example.com/", "https://api.example.com/api/job/search"], session.calls)
        self.assertTrue(session.mcloud_cws_pagination["identity_binding_verified"])  # type: ignore[attr-defined]
        self.assertEqual("Windsor, ON, CA", jobs[0].location)

    def test_same_host_filtered_listing_does_not_inherit_organization_identity(self):
        target = self.target()
        identity = self.identity(target.organization_id)
        body = self.search()

        class Session:
            def get(self, url, **kwargs):
                if url == target.careers_url:
                    return Response(identity, url=url, content_type="text/html")
                route = _search_url(url, kwargs)
                return Response(body, url=route + "&department=Sales", content_type="application/json")

        with self.assertRaisesRegex(AdapterError, "identity mismatch"):
            mcloud_cws.fetch_jobs(Session(), target)

    @patch.object(mcloud_cws.time, "sleep", return_value=None)
    def test_downward_clamp_uses_observed_offset(self, _sleep: object) -> None:
        parent = self
        organization = str(self.target().organization_id)

        class Session:
            def __init__(self) -> None:
                self.offsets: list[int] = []

            def get(self, url: str, **kwargs: object) -> Response:
                if "careers.example.com" in url:
                    return Response(
                        parent.identity(organization), url=url, content_type="text/html"
                    )
                offset = int(kwargs["params"]["offset"])  # type: ignore[index]
                self.offsets.append(offset)
                return Response(
                    parent.search_page((offset + 101,), total=2),
                    url=_search_url(url, kwargs),
                    content_type="application/json",
                )

        session = Session()
        jobs = mcloud_cws.fetch_jobs(
            session,
            self.target(page_size=2, max_pages=1, max_jobs=1),
            5,
        )  # type: ignore[arg-type]

        self.assertEqual(len(jobs), 2)
        self.assertEqual(session.offsets, [0, 1])
        self.assertEqual(session.mcloud_cws_pagination["effective_server_page_size"], 1)  # type: ignore[attr-defined]

    def test_upward_response_is_accepted_when_total_is_coherent(self) -> None:
        parent = self
        organization = str(self.target().organization_id)

        class Session:
            def get(self, url: str, **kwargs: object) -> Response:
                if "careers.example.com" in url:
                    return Response(
                        parent.identity(organization), url=url, content_type="text/html"
                    )
                return Response(
                    parent.search_page((201, 202), total=2),
                    url=_search_url(url, kwargs),
                    content_type="application/json",
                )

        session = Session()
        jobs = mcloud_cws.fetch_jobs(
            session,
            self.target(page_size=1, max_pages=1, max_jobs=1),
            5,
        )  # type: ignore[arg-type]

        self.assertEqual(len(jobs), 2)
        self.assertTrue(session.mcloud_cws_pagination["page_size_was_expanded"])  # type: ignore[attr-defined]

    @patch.object(mcloud_cws.time, "sleep", return_value=None)
    def test_variable_pages_progress_by_returned_rows(self, _sleep: object) -> None:
        parent = self
        organization = str(self.target().organization_id)
        pages = [(301, 302, 303), (304, 305), (306, 307, 308, 309)]

        class Session:
            def __init__(self) -> None:
                self.offsets: list[int] = []

            def get(self, url: str, **kwargs: object) -> Response:
                if "careers.example.com" in url:
                    return Response(
                        parent.identity(organization), url=url, content_type="text/html"
                    )
                self.offsets.append(int(kwargs["params"]["offset"]))  # type: ignore[index]
                return Response(
                    parent.search_page(pages.pop(0), total=9),
                    url=_search_url(url, kwargs),
                    content_type="application/json",
                )

        session = Session()
        jobs = mcloud_cws.fetch_jobs(
            session,
            self.target(page_size=5, max_pages=2, max_jobs=20),
            5,
        )  # type: ignore[arg-type]

        self.assertEqual(len(jobs), 9)
        self.assertEqual(session.offsets, [0, 3, 5])
        self.assertEqual(session.mcloud_cws_pagination["effective_server_page_size"], 2)  # type: ignore[attr-defined]
        self.assertFalse(session.mcloud_cws_pagination["page_size_stable_across_pages"])  # type: ignore[attr-defined]

    def test_declared_external_ats_url_uses_verified_first_party_detail_route(self) -> None:
        parent = self
        organization = str(self.target().organization_id)
        external_url = (
            "https://jobs.groupe-psa.com/Pages/Offre/detailoffre.aspx"
            "?idOffre=123&idOrigine=502&offerReference=2026-123"
        )

        class Session:
            def get(self, url: str, **kwargs: object) -> Response:
                if "careers.example.com" in url:
                    body = parent.identity(
                        organization, ats_hosts=("jobs.groupe-psa.com",)
                    )
                    return Response(body, url=url, content_type="text/html")
                return Response(
                    parent.search(job_url=external_url),
                    url=_search_url(url, kwargs),
                    content_type="application/json",
                )

        session = Session()
        jobs = mcloud_cws.fetch_jobs(session, self.target(), 5)  # type: ignore[arg-type]
        self.assertEqual("https://careers.example.com/job/123", jobs[0].url)
        self.assertEqual(external_url, jobs[0].raw_metadata["source_job_url"])
        self.assertEqual(
            ["jobs.groupe-psa.com"],
            session.mcloud_cws_pagination["declared_ats_hosts"],  # type: ignore[attr-defined]
        )

    def test_undeclared_external_ats_host_still_fails_closed(self) -> None:
        parent = self
        organization = str(self.target().organization_id)
        external_url = "https://untrusted.example.net/job?offerReference=2026-123"

        class Session:
            def get(self, url: str, **kwargs: object) -> Response:
                if "careers.example.com" in url:
                    return Response(
                        parent.identity(organization), url=url, content_type="text/html"
                    )
                return Response(
                    parent.search(job_url=external_url),
                    url=_search_url(url, kwargs),
                    content_type="application/json",
                )

        with self.assertRaisesRegex(AdapterError, "official allowed-host URL"):
            mcloud_cws.fetch_jobs(Session(), self.target(), 5)  # type: ignore[arg-type]

    def test_declared_external_ats_url_requires_exact_job_reference(self) -> None:
        parent = self
        organization = str(self.target().organization_id)
        external_url = (
            "https://jobs.groupe-psa.com/Pages/Offre/detailoffre.aspx"
            "?offerReference=2026-999"
        )

        class Session:
            def get(self, url: str, **kwargs: object) -> Response:
                if "careers.example.com" in url:
                    body = parent.identity(
                        organization, ats_hosts=("jobs.groupe-psa.com",)
                    )
                    return Response(body, url=url, content_type="text/html")
                return Response(
                    parent.search(job_url=external_url),
                    url=_search_url(url, kwargs),
                    content_type="application/json",
                )

        with self.assertRaisesRegex(AdapterError, "matching stable job reference"):
            mcloud_cws.fetch_jobs(Session(), self.target(), 5)  # type: ignore[arg-type]

    def test_first_party_job_url_requires_the_same_stable_id(self) -> None:
        parent = self
        organization = str(self.target().organization_id)

        class Session:
            def get(self, url: str, **kwargs: object) -> Response:
                if "careers.example.com" in url:
                    return Response(
                        parent.identity(organization), url=url, content_type="text/html"
                    )
                return Response(
                    parent.search(
                        job_url="https://careers.example.com/job/999/wrong-job/"
                    ),
                    url=_search_url(url, kwargs),
                    content_type="application/json",
                )

        with self.assertRaisesRegex(AdapterError, "matching stable job path"):
            mcloud_cws.fetch_jobs(Session(), self.target(), 5)  # type: ignore[arg-type]

    def test_changed_official_organization_fails_before_api(self) -> None:
        parent = self

        class Session:
            def get(self, url: str, **kwargs: object) -> Response:
                body = parent.identity("companies/00000000-0000-0000-0000-000000000000")
                return Response(body, url=url, content_type="text/html")

        with self.assertRaisesRegex(AdapterError, "configured organization"):
            mcloud_cws.fetch_jobs(Session(), self.target(), 5)  # type: ignore[arg-type]

    @patch.object(mcloud_cws.time, "sleep", return_value=None)
    def test_total_increase_is_usable_incomplete_with_diagnostics(
        self, _sleep: object
    ) -> None:
        parent = self
        organization = str(self.target().organization_id)

        class Session:
            def __init__(self) -> None:
                self.api_params: list[dict[str, object]] = []

            def get(self, url: str, **kwargs: object) -> Response:
                if "careers.example.com" in url:
                    return Response(
                        parent.identity(organization), url=url, content_type="text/html"
                    )
                params = dict(kwargs["params"])  # type: ignore[arg-type]
                self.api_params.append(params)
                page = len(self.api_params)
                body = parent.search_page(
                    (101, 102) if page == 1 else (103, 104),
                    total=20 if page == 1 else 21,
                )
                return Response(body, url=_search_url(url, kwargs), content_type="application/json")

        session = Session()
        jobs = mcloud_cws.fetch_jobs(
            session,
            self.target(page_size=2, max_pages=2, max_jobs=4),
            5,
        )  # type: ignore[arg-type]
        pagination = session.mcloud_cws_pagination  # type: ignore[attr-defined]
        self.assertEqual(len(jobs), 4)
        self.assertEqual([item["offset"] for item in session.api_params], [0, 2])
        self.assertEqual(pagination["initial_total_available"], 20)
        self.assertEqual(pagination["final_total_available"], 21)
        self.assertEqual(pagination["total_available"], 21)
        self.assertEqual(pagination["observed_total_counts"], [20, 21])
        self.assertTrue(pagination["total_count_changed"])
        self.assertEqual(pagination["stop_reason"], "collection_changed_during_scan")
        self.assertEqual(pagination["scan_completeness_reason"], "collection_changed_during_scan")
        self.assertEqual(
            pagination["warnings"],
            ["M-Cloud total job count changed during pagination: 20 -> 21"],
        )
        self.assertEqual(pagination["diagnostics"][0]["level"], "warning")

    @patch.object(mcloud_cws.time, "sleep", return_value=None)
    def test_total_decrease_is_usable_incomplete(
        self, _sleep: object
    ) -> None:
        parent = self
        organization = str(self.target().organization_id)
        bodies = [
            parent.search_page((201, 202), total=20),
            parent.search_page((203, 204), total=3),
        ]

        class Session:
            def get(self, url: str, **kwargs: object) -> Response:
                if "careers.example.com" in url:
                    return Response(
                        parent.identity(organization), url=url, content_type="text/html"
                    )
                return Response(
                    bodies.pop(0), url=_search_url(url, kwargs), content_type="application/json"
                )

        session = Session()
        jobs = mcloud_cws.fetch_jobs(
            session,
            self.target(page_size=2, max_pages=2, max_jobs=5),
            5,
        )  # type: ignore[arg-type]
        pagination = session.mcloud_cws_pagination  # type: ignore[attr-defined]
        self.assertEqual(len(jobs), 4)
        self.assertEqual(pagination["observed_total_counts"], [20, 3])
        self.assertEqual(pagination["final_total_available"], 3)
        self.assertEqual(pagination["stop_reason"], "collection_changed_during_scan")

    @patch.object(mcloud_cws.time, "sleep", return_value=None)
    def test_total_drift_and_overlap_are_both_recorded(
        self, _sleep: object
    ) -> None:
        parent = self
        organization = str(self.target().organization_id)
        bodies = [
            parent.search_page((301, 302), total=20),
            parent.search_page((302, 303), total=21),
        ]

        class Session:
            def get(self, url: str, **kwargs: object) -> Response:
                if "careers.example.com" in url:
                    return Response(
                        parent.identity(organization), url=url, content_type="text/html"
                    )
                return Response(
                    bodies.pop(0), url=_search_url(url, kwargs), content_type="application/json"
                )

        session = Session()
        jobs = mcloud_cws.fetch_jobs(
            session,
            self.target(page_size=2, max_pages=2, max_jobs=4),
            5,
        )  # type: ignore[arg-type]
        self.assertEqual(len(jobs), 3)
        self.assertEqual(session.mcloud_cws_pagination["overlapping_jobs_skipped"], 1)  # type: ignore[attr-defined]
        self.assertEqual(
            session.mcloud_cws_pagination["scan_completeness_reason"],  # type: ignore[attr-defined]
            "collection_changed_during_scan",
        )

    @patch.object(mcloud_cws.time, "sleep", return_value=None)
    def test_malformed_later_total_still_fails_closed(self, _sleep: object) -> None:
        parent = self
        organization = str(self.target().organization_id)
        malformed = json.loads(parent.search_page((403, 404), total=21))
        malformed["totalHits"] = "21"
        bodies = [
            parent.search_page((401, 402), total=20),
            json.dumps(malformed),
        ]

        class Session:
            def get(self, url: str, **kwargs: object) -> Response:
                if "careers.example.com" in url:
                    return Response(
                        parent.identity(organization), url=url, content_type="text/html"
                    )
                return Response(
                    bodies.pop(0), url=_search_url(url, kwargs), content_type="application/json"
                )

        with self.assertRaisesRegex(AdapterError, "totalHits is invalid"):
            mcloud_cws.fetch_jobs(
                Session(),
                self.target(page_size=2, max_pages=2, max_jobs=4),
                5,
            )  # type: ignore[arg-type]


if __name__ == "__main__":
    unittest.main()
