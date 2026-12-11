"""Shopify careers adapter.

Shopify embeds careers inventory in React Router stream data or in its
server-rendered RoleBrowser component. Both counted layouts reconcile the
embedded inventory against the visible listing.
"""

from __future__ import annotations

import json
import re
from collections.abc import Mapping
from typing import Any, List
from urllib.parse import parse_qs, urlparse, urlunparse

import requests
from lxml import etree, html

from src.scraper.company_careers.listing_completion import (
    MAX_RAW_JOBS_PER_SOURCE,
    json_pagination_evidence,
    record_terminal_evidence,
)
from src.scraper.company_careers.models import (
    AdapterError,
    CompanyTarget,
    JobRecord,
    SourceScanMetadata,
    explicit_adapter_result,
    publish_source_scan_metadata,
)


CAREERS_URL = "https://www.shopify.com/careers"
CAREERS_HOST = "www.shopify.com"
ROUTE_KEY = "($locale)/careers"
COLLECTION_KEY = "jobPostingsWithJobs"
ROLE_COLLECTION_KEY = "roles"
ROLE_VARIANT = "react_router_careers_roles_v1"
ROLE_SECTION = "find-your-quest"
ROLE_BROWSER_MODULE = re.compile(
    r"https://shopify-assets\.shopifycdn\.com/shopifycloud/world/brochure/"
    r"shopify-dotcom-production/assets/remix3/RoleBrowser\.island-[A-Za-z0-9_-]+\.js"
)
ROLE_HREF = re.compile(r"/careers/[a-z0-9]+(?:-[a-z0-9]+)*_([a-f0-9-]{36})")
UUID_RE = re.compile(
    r"^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$",
    re.I,
)
STREAM_RE = re.compile(
    r"window\.__reactRouterContext\.streamController\.enqueue\((\".*?\")\);</script>",
    re.S,
)


@explicit_adapter_result
def fetch_jobs(session: requests.Session, target: CompanyTarget, timeout: int = 20) -> List[JobRecord]:
    if target.name != "Shopify" or target.platform != "shopify":
        raise AdapterError("Shopify adapter requires the exact Shopify target")
    response = session.get(
        CAREERS_URL,
        headers={
            "User-Agent": "Mozilla/5.0",
            "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
        },
        timeout=timeout,
    )
    if response.status_code != 200:
        raise AdapterError(f"Shopify HTTP {response.status_code}")
    content_type = str(getattr(response, "headers", {}).get("content-type", ""))
    if content_type and "html" not in content_type.casefold():
        raise AdapterError("Shopify careers response was not HTML")
    if len(bytes(getattr(response, "content", b"") or b"")) > int(
        target.max_response_bytes
    ):
        raise AdapterError("Shopify careers response exceeded max_response_bytes")
    final_url = str(getattr(response, "url", "") or CAREERS_URL)
    if _canonical_careers_url(final_url) != CAREERS_URL:
        raise AdapterError("Shopify careers response left the exact canonical route")

    if target.endpoint_variant == ROLE_VARIANT:
        return _fetch_counted_roles(session, target, response.text)

    route, entries = _extract_atomic_collection(response.text)
    if len(entries) > MAX_RAW_JOBS_PER_SOURCE:
        raise AdapterError("Shopify atomic collection exceeded the hard job ceiling")
    _validate_route_identity(route)
    postings = [_validate_collection_entry(entry) for entry in entries]
    if not postings:
        raise AdapterError("Shopify careers page did not contain job postings")

    jobs: list[JobRecord] = []
    seen_ids: set[str] = set()
    seen_urls: set[str] = set()
    for posting in postings:
        job_id = _uuid(posting.get("id"), "posting ID")
        title = _clean(posting.get("title"))
        if not title:
            raise AdapterError("Shopify embedded collection has a job without a title")
        if job_id in seen_ids:
            raise AdapterError("Shopify embedded collection repeated a stable job ID")
        url = _job_url(posting.get("externalLink"), job_id)
        if _job_url(posting.get("applyLink"), job_id) != url:
            raise AdapterError("Shopify embedded collection has conflicting job URLs")
        if url in seen_urls:
            raise AdapterError("Shopify embedded collection repeated a canonical job URL")
        seen_ids.add(job_id)
        seen_urls.add(url)
        location = (
            _clean(posting.get("locationExternalName"))
            or _clean(posting.get("locationName"))
            or _clean(posting.get("workplaceType"))
        )
        department = _clean(posting.get("departmentName"))
        jobs.append(
            JobRecord(
                job_id=job_id,
                title=title,
                company=target.name,
                location=location,
                url=url,
                updated_at=_clean(posting.get("updatedAt"))
                or _clean(posting.get("publishedDate")),
                source="custom:shopify",
                departments=[department] if department else [],
                offices=[location] if location else [],
                raw_metadata={
                    "platform": "shopify",
                    "endpoint_variant": "react_router_atomic_collection",
                    "collection_key": COLLECTION_KEY,
                    "posting_id": job_id,
                    "ats_job_id": _uuid(posting.get("jobId"), "ATS job ID"),
                },
            )
        )

    metadata = SourceScanMetadata(
        endpoint_variant="react_router_atomic_collection",
        request_method="GET",
        total_available=len(jobs),
        pages_requested=1,
        pages_completed=1,
        jobs_normalized=len(jobs),
        maximum_results=MAX_RAW_JOBS_PER_SOURCE,
        rejected_record_count=0,
        source_identity_status="validated",
        source_identity_diagnostic=(
            "The exact canonical Shopify careers route supplied the named "
            "jobPostingsWithJobs collection and every posting URL matched its UUID"
        ),
        scan_complete=True,
        scan_completeness_reason="complete_embedded_collection",
        stop_reason="complete_embedded_collection",
        complete_collection_response=True,
    )
    record_terminal_evidence(
        metadata,
        "complete_collection_response",
        COLLECTION_KEY,
        has_more=False,
        terminal_page_observed=True,
        complete_collection_response=True,
    )
    publish_source_scan_metadata(session, metadata)
    return jobs


def _fetch_counted_roles(session: requests.Session, target: CompanyTarget, document: str) -> List[JobRecord]:
    root, listing = _counted_role_listing(document)
    hydration = root.xpath('//*[@id="rmx-data"]')
    if hydration:
        if STREAM_RE.search(document):
            raise AdapterError("Shopify careers page exposed competing inventory formats")
        route, roles = _extract_role_browser(hydration, listing)
    else:
        route, roles = _extract_atomic_collection(document, ROLE_COLLECTION_KEY)
        _validate_route_identity(route)
        if route.get("isCareersUplift") is not True:
            raise AdapterError("Shopify careers stream did not identify the reviewed role layout")
    if not 0 < len(roles) <= MAX_RAW_JOBS_PER_SOURCE:
        raise AdapterError("Shopify counted roles did not match the reviewed nonempty careers layout")
    evidence = json_pagination_evidence(route)
    if (
        evidence.status() in {"malformed", "conflicting", "continuation"}
        or evidence.reported_total not in (None, len(roles))
    ):
        raise AdapterError("Shopify counted roles exposed contradictory or continuing pagination")

    jobs: list[JobRecord] = []
    paths: list[str] = []
    ids: set[str] = set()
    for role in roles:
        if not isinstance(role, Mapping):
            raise AdapterError("Shopify careers roles contained a malformed entry")
        stable_id = _uuid(role.get("id"), "role ID")
        path = _clean(role.get("href"))
        matched = ROLE_HREF.fullmatch(path)
        title = _clean(role.get("title"))
        location = _clean(role.get("location"))
        if not matched or matched[1] != stable_id or stable_id in ids or not title or not location:
            raise AdapterError("Shopify careers roles lacked unique attributable job identity or fields")
        ids.add(stable_id)
        paths.append(path)
        department = _clean(role.get("discipline"))
        jobs.append(JobRecord(
            job_id=stable_id, title=title, company=target.name, location=location,
            url=f"https://{CAREERS_HOST}{path}", updated_at="", source="custom:shopify",
            departments=[department] if department else [], offices=[location],
            raw_metadata={"platform": "shopify", "endpoint_variant": ROLE_VARIANT, "posting_id": stable_id},
        ))
    _validate_rendered_role_count(listing, paths)
    metadata = SourceScanMetadata(
        endpoint_variant=ROLE_VARIANT, request_method="GET", total_available=len(jobs),
        pages_requested=1, pages_completed=1, jobs_normalized=len(jobs),
        maximum_results=MAX_RAW_JOBS_PER_SOURCE, rejected_record_count=0, authoritative_total_present=True,
        source_identity_status="validated",
        source_identity_diagnostic="Exact Shopify careers route, rendered role total and stable job paths matched",
        scan_complete=True, scan_completeness_reason="reported_total_reached",
        stop_reason="reported_total_reached", complete_collection_response=True,
    )
    record_terminal_evidence(
        metadata, "authoritative_total", len(jobs), has_more=False,
        terminal_page_observed=True, complete_collection_response=True,
    )
    publish_source_scan_metadata(session, metadata)
    return jobs


def _counted_role_listing(document: str) -> tuple[Any, Any]:
    try:
        root = html.fromstring(document)
    except (ValueError, etree.ParserError) as exc:
        raise AdapterError("Shopify counted roles document could not be parsed") from exc
    canonical = root.xpath('//link[@rel="canonical"]/@href')
    scope = root.xpath("//section[@id=$section]", section=ROLE_SECTION)
    if canonical != [CAREERS_URL] or len(scope) != 1 or root.xpath(
        '//*[contains(concat(" ", normalize-space(@rel), " "), " next ")]'
    ):
        raise AdapterError("Shopify counted roles lacked one canonical listing without server continuation")
    return root, scope[0]


def _extract_role_browser(scripts: list[Any], listing: Any) -> tuple[Mapping[str, Any], list[Any]]:
    if len(scripts) != 1:
        raise AdapterError("Shopify careers page exposed ambiguous hydration data")
    script = scripts[0]
    if script.tag != "script" or script.get("type") != "application/json" or script.get("src") is not None:
        raise AdapterError("Shopify careers hydration did not supply inline JSON")
    try:
        payload = json.loads(script.text or "", object_pairs_hook=_unique_json_object)
    except (ValueError, RecursionError) as exc:
        raise AdapterError("Shopify careers hydration was not unambiguous JSON") from exc
    components = payload.get("h") if isinstance(payload, Mapping) else None
    if not isinstance(components, Mapping):
        raise AdapterError("Shopify careers hydration lacked its component registry")
    browsers = [
        (key, component) for key, component in components.items()
        if isinstance(component, Mapping) and component.get("exportName") == "RoleBrowser"
    ]
    if len(browsers) != 1:
        raise AdapterError("Shopify careers hydration lacked one exact RoleBrowser component")
    key, component = browsers[0]
    module = component.get("moduleUrl")
    props = component.get("props")
    mounts = [(node.text or "").strip() for node in listing.xpath(".//comment()")]
    if (
        not re.fullmatch(r"h[0-9a-f]{8}", key)
        or mounts.count(f"rmx:h:{key}") != 1
        or not isinstance(module, str)
        or not ROLE_BROWSER_MODULE.fullmatch(module)
        or not isinstance(props, Mapping)
        or props.get("id") != ROLE_SECTION
    ):
        raise AdapterError("Shopify RoleBrowser was not bound to the canonical careers listing")
    roles = props.get(ROLE_COLLECTION_KEY)
    if not isinstance(roles, list):
        raise AdapterError("Shopify RoleBrowser lacked the role inventory array")
    return props, roles


def _unique_json_object(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    result = dict(pairs)
    if len(result) != len(pairs):
        raise ValueError("Duplicate object field in Shopify careers hydration")
    return result


def _validate_rendered_role_count(listing: Any, paths: list[str]) -> None:
    totals = listing.xpath('.//p[@role="status" and @aria-atomic="true"]')
    expected_label = f"{len(paths)} {'role' if len(paths) == 1 else 'roles'}"
    if len(totals) != 1 or ' '.join(totals[0].text_content().split()) != expected_label:
        raise AdapterError("Shopify rendered total did not match the embedded role inventory")
    controls = listing.xpath('.//button[normalize-space(.)="Load more"]')
    visible = [href for href in listing.xpath('.//a/@href') if ROLE_HREF.fullmatch(href)]
    if not visible or visible != paths[:len(visible)]:
        raise AdapterError("Shopify rendered jobs did not match the embedded role inventory")
    if len(visible) < len(paths):
        if len(controls) != 1 or controls[0].get("type") != "button" or not controls[0].get("aria-controls"):
            raise AdapterError("Shopify counted roles lacked the reviewed client-side reveal button")
        results = listing.xpath('.//*[@id=$control]', control=controls[0].get("aria-controls"))
        if len(results) != 1 or results[0].xpath('.//a/@href') != visible:
            raise AdapterError("Shopify client-side reveal did not control the validated role list")
    elif controls:
        raise AdapterError("Shopify exposed a reveal button after all roles were rendered")


def _extract_atomic_collection(document: str, collection_key: str = COLLECTION_KEY) -> tuple[Mapping[str, Any], list[Any]]:
    candidates: list[tuple[Mapping[str, Any], list[Any]]] = []
    for match in STREAM_RE.finditer(document):
        try:
            stream_payload = json.loads(match.group(1))
            encoded_values = json.loads(stream_payload)
        except json.JSONDecodeError as exc:
            raise AdapterError(f"Could not decode Shopify embedded data: {exc}") from exc
        if not isinstance(encoded_values, list):
            raise AdapterError("Shopify embedded stream was not a devalue reference list")
        root = _decode_devalue(encoded_values)
        loader_data = root.get("loaderData") if isinstance(root, Mapping) else None
        route = loader_data.get(ROUTE_KEY) if isinstance(loader_data, Mapping) else None
        if isinstance(route, Mapping) and collection_key in route:
            collection = route.get(collection_key)
            if not isinstance(collection, list):
                raise AdapterError("Shopify atomic careers collection was not a list")
            candidates.append((route, collection))
    if len(candidates) != 1:
        raise AdapterError("Shopify careers page did not expose one exact atomic collection")
    return candidates[0]


def _extract_job_postings(html: str) -> List[dict]:
    match = STREAM_RE.search(html)
    if not match:
        return []

    try:
        stream_payload = json.loads(match.group(1))
        encoded_values = json.loads(stream_payload)
    except json.JSONDecodeError as exc:
        raise AdapterError(f"Could not decode Shopify embedded data: {exc}") from exc

    root = _decode_devalue(encoded_values)
    postings: List[dict] = []
    _walk_job_postings(root, postings)
    return postings


def _decode_devalue(values: list) -> Any:
    def decode_ref(index: int, seen: set[int]) -> Any:
        if index < 0:
            return None
        if index >= len(values):
            raise AdapterError("Shopify embedded data referenced an out-of-range value")
        if index in seen:
            return None
        seen.add(index)
        decoded = decode_value(values[index], seen)
        seen.remove(index)
        return decoded

    def decode_key(key: str, seen: set[int]) -> str:
        if re.fullmatch(r"_\d+", key):
            return str(decode_ref(int(key[1:]), seen))
        return key

    def decode_value(value: Any, seen: set[int]) -> Any:
        if isinstance(value, dict):
            return {
                decode_key(key, seen): decode_ref(item, seen)
                if isinstance(item, int) and not isinstance(item, bool)
                else decode_value(item, seen)
                for key, item in value.items()
            }
        if isinstance(value, list):
            return [
                decode_ref(item, seen)
                if isinstance(item, int) and not isinstance(item, bool)
                else decode_value(item, seen)
                for item in value
            ]
        return value

    if not values:
        raise AdapterError("Shopify embedded data was empty")
    return decode_ref(0, set())


def _walk_job_postings(value: Any, postings: List[dict]) -> None:
    if isinstance(value, dict):
        posting = value.get("jobPosting")
        if isinstance(posting, dict) and posting.get("title"):
            postings.append(posting)
        for item in value.values():
            _walk_job_postings(item, postings)
    elif isinstance(value, list):
        for item in value:
            _walk_job_postings(item, postings)


def _validate_route_identity(route: Mapping[str, Any]) -> None:
    if (
        _canonical_careers_url(route.get("url")) != CAREERS_URL
        or _canonical_careers_url(route.get("canonicalUrl")) != CAREERS_URL
        or route.get("rootDomain") != "shopify.com"
        or route.get("fileRoutePath") != "/careers"
        or route.get("handle") != "careers"
    ):
        raise AdapterError(
            "Shopify embedded collection did not match the canonical careers route"
        )
    forbidden = {
        "cursor", "nextCursor", "hasMore", "pagination", "page", "pageInfo",
        "totalPages", "query", "keyword", "filters",
    }
    if forbidden.intersection(route):
        raise AdapterError(
            "Shopify embedded careers collection exposed filter or pagination state"
        )


def _validate_collection_entry(entry: Any) -> Mapping[str, Any]:
    if not isinstance(entry, Mapping):
        raise AdapterError("Shopify atomic collection contained a malformed entry")
    job = entry.get("job")
    posting = entry.get("jobPosting")
    if not isinstance(job, Mapping) or not isinstance(posting, Mapping):
        raise AdapterError("Shopify atomic collection entry lacked job/posting objects")
    posting_id = _uuid(posting.get("id"), "posting ID")
    ats_job_id = _uuid(posting.get("jobId"), "ATS job ID")
    if _uuid(job.get("id"), "linked job ID") != ats_job_id:
        raise AdapterError("Shopify posting crossed its linked ATS job identity")
    posting_ids = job.get("jobPostingIds")
    if not isinstance(posting_ids, list) or posting_id not in posting_ids:
        raise AdapterError("Shopify linked ATS job did not corroborate the posting ID")
    if posting.get("isListed") is not True or posting.get("status") != "Published":
        raise AdapterError("Shopify atomic collection contained a non-published posting")
    return posting


def _canonical_careers_url(value: Any) -> str:
    parsed = urlparse(_clean(value))
    if (
        parsed.scheme != "https"
        or parsed.netloc.casefold() != CAREERS_HOST
        or parsed.path.rstrip("/") != "/careers"
        or parsed.params
        or parsed.query
        or parsed.fragment
        or parsed.username
        or parsed.password
    ):
        return ""
    return CAREERS_URL


def _job_url(value: Any, posting_id: str) -> str:
    parsed = urlparse(_clean(value))
    query = parse_qs(parsed.query, keep_blank_values=True)
    if (
        parsed.scheme != "https"
        or parsed.netloc.casefold() != CAREERS_HOST
        or parsed.path.rstrip("/") != "/careers"
        or parsed.params
        or parsed.fragment
        or parsed.username
        or parsed.password
        or query != {"ashby_jid": [posting_id]}
    ):
        raise AdapterError("Shopify posting has no canonical job-specific URL")
    return urlunparse(parsed._replace(fragment=""))


def _uuid(value: Any, label: str) -> str:
    result = _clean(value)
    if not UUID_RE.fullmatch(result):
        raise AdapterError(f"Shopify embedded collection has an invalid {label}")
    return result


def _clean(value: Any) -> str:
    return " ".join(str(value or "").split())
