"""IBM Careers search adapter used for HashiCorp roles after the IBM acquisition."""

from __future__ import annotations

import math
import re
from urllib.parse import parse_qs, urlsplit
from typing import Any, List

import requests

from src.scraper.company_careers.models import (
    AdapterError,
    CompanyTarget,
    JobRecord,
    SourceScanMetadata,
    explicit_adapter_result,
    publish_source_scan_metadata,
)
from src.scraper.company_careers.listing_completion import record_terminal_evidence


SEARCH_URL = "https://www-api.ibm.com/search/api/v2"
PAGE_SIZE = 100
DEFAULT_SEARCH_TERMS = ["hashicorp"]


@explicit_adapter_result
def fetch_jobs(session: requests.Session, target: CompanyTarget, timeout: int = 20) -> List[JobRecord]:
    search_terms = target.search_terms or DEFAULT_SEARCH_TERMS
    jobs: List[JobRecord] = []
    by_id: dict[str, JobRecord] = {}
    metadata = SourceScanMetadata(
        endpoint_variant="search_terms_offset_v2",
        page_size=PAGE_SIZE, scope_unproven=True, unverified_job_ownership=True,
        maximum_pages=max(1, target.max_pages),
    )
    publish_source_scan_metadata(session, metadata)
    safety_limited = False
    extra_request_allowance = 10
    source_request_ceiling = len(search_terms) * max(1, target.max_pages) + extra_request_allowance

    for term in search_terms:
        term_seen: set[str] = set()
        term_complete = False
        observed_total: int | None = None
        normal_pages = max(1, target.max_pages)
        for page in range(normal_pages + extra_request_allowance):
            if page >= normal_pages:
                required_pages = (
                    math.ceil(observed_total / PAGE_SIZE)
                    if observed_total is not None
                    else None
                )
                if (
                    required_pages is None
                    or required_pages > normal_pages + extra_request_allowance
                    or metadata["pages_requested"] >= source_request_ceiling
                ):
                    break
            metadata["pages_requested"] += 1
            response = session.post(
                SEARCH_URL,
                json=_request_body(term, page),
                headers={
                    "User-Agent": "Mozilla/5.0",
                    "Accept": "application/json",
                    "Content-Type": "application/json",
                    "Referer": "https://www.ibm.com/",
                },
                timeout=timeout, allow_redirects=False,
            )
            if response.status_code != 200:
                raise AdapterError(f"IBM Careers search HTTP {response.status_code}")

            items, current_total = _listing(response.json())
            metadata["pages_completed"] += 1
            if page == 0:
                observed_total = current_total
                if len(search_terms) == 1:
                    metadata["total_available"] = current_total
                    metadata["authoritative_total_present"] = current_total is not None
            elif current_total is None or current_total != observed_total:
                metadata["total_count_changed"] = True
                raise AdapterError("IBM Careers authoritative total changed during pagination")
            if getattr(response, "url", None) != SEARCH_URL or getattr(response, "history", ()):
                raise AdapterError("IBM Careers response identity mismatch")
            if len(items) > PAGE_SIZE or (
                current_total is not None and len(items) != min(PAGE_SIZE, current_total - page * PAGE_SIZE)
            ):
                metadata["pagination_evidence_conflicting"] = True
                raise AdapterError("IBM Careers window contradicts the authoritative total")

            for hit in items:
                source = hit.get("_source") if isinstance(hit, dict) else {}
                if not isinstance(source, dict):
                    raise AdapterError("IBM Careers returned a malformed search hit")
                job_id = _job_id(source, target)
                if job_id in term_seen:
                    raise AdapterError("IBM Careers duplicate stable ID in one query")
                term_seen.add(job_id)
                location = str(source.get("field_keyword_19") or "")
                job = JobRecord(
                    job_id=job_id,
                    title=str(source.get("title") or ""),
                    company=target.name,
                    location=location,
                    url=str(source.get("url") or ""),
                    updated_at="",
                    source="custom:ibm_search",
                    departments=[str(source.get("field_keyword_08"))]
                    if source.get("field_keyword_08")
                    else [],
                    offices=[location] if location else [],
                    description=source.get("description"),
                )
                if job_id in by_id:
                    if by_id[job_id].to_dict() != job.to_dict():
                        raise AdapterError("IBM Careers returned a conflicting duplicate stable ID")
                    continue
                by_id[job_id] = job
                jobs.append(job)

            if observed_total is None:
                metadata.update(scan_completeness_reason="exact_total_unavailable",
                                stop_reason="exact_total_unavailable")
                return jobs
            if len(term_seen) == observed_total:
                term_complete = True
                break
        if not term_complete:
            safety_limited = True
            break

    # A keyword index cannot prove the default employer inventory or a
    # subsidiary relationship. Report exact traversal separately from scope.
    if not safety_limited:
        record_terminal_evidence(metadata, "search_terms_terminal", "all_search_terms_exhausted",
                                 has_more=False, terminal_page_observed=True)
    metadata.update(scan_complete=False, safety_limit_reached=safety_limited,
                    scan_completeness_reason="safety_limit_reached" if safety_limited else "query_scope_unproven",
                    stop_reason="maximum_pages_reached" if safety_limited else "query_scope_unproven")
    return jobs


def _listing(payload: Any) -> tuple[list[Any], int | None]:
    if not isinstance(payload, dict) or not isinstance(payload.get("hits"), dict):
        raise AdapterError("IBM Careers search response is missing its hits object")
    hits = payload["hits"]
    items = hits.get("hits")
    if not isinstance(items, list):
        raise AdapterError("IBM Careers search response is missing its hits list")
    raw_total = hits.get("total")
    if raw_total is None:
        return items, None
    if isinstance(raw_total, dict):
        if raw_total.get("relation") != "eq":
            return items, None
        raw_total = raw_total.get("value")
    if isinstance(raw_total, bool) or not isinstance(raw_total, int) or raw_total < 0:
        raise AdapterError("IBM Careers hits.total must be a non-negative integer")
    return items, raw_total


def _request_body(term: str, page: int) -> dict:
    return {
        "appId": "careers",
        "scopes": ["careers2"],
        "query": {
            "bool": {
                "must": [
                    {
                        "simple_query_string": {
                            "query": term,
                            "fields": [
                                "keywords^1",
                                "body^1",
                                "url^2",
                                "description^2",
                                "h1s_content^2",
                                "title^3",
                                "field_text_01",
                            ],
                        }
                    }
                ]
            }
        },
        "from": page * PAGE_SIZE,
        "size": PAGE_SIZE,
        "sort": [{"_score": "desc"}, {"pageviews": "desc"}],
        "lang": "zz",
        "localeSelector": {},
        "sm": {"query": term, "lang": "zz"},
        "_source": [
            "_id",
            "title",
            "url",
            "description",
            "language",
            "entitled",
            "field_keyword_17",
            "field_keyword_08",
            "field_keyword_18",
            "field_keyword_19",
        ],
    }


def _job_id(source: dict[str, Any], target: CompanyTarget) -> str:
    url = urlsplit(str(source.get("url") or ""))
    ids = parse_qs(url.query, keep_blank_values=True).get("jobId", [])
    if (url.scheme != "https" or url.netloc != "careers.ibm.com"
            or (target.allowed_apply_hosts and url.netloc not in target.allowed_apply_hosts)
            or url.path != "/careers/JobDetail" or url.fragment
            or len(ids) != 1 or not re.fullmatch(r"[0-9]+", ids[0])
            or not isinstance(source.get("title"), str) or not source["title"].strip()):
        raise AdapterError("IBM Careers job identity mismatch")
    return ids[0]
