"""Allowlisted observations from an adapter's existing acquisition."""

from __future__ import annotations

from contextlib import contextmanager
import json
import re
from typing import Any, Iterator, Mapping
from urllib.parse import parse_qs, urlsplit

import requests

from .models import AdapterError, ItemFailure
from .mutable_collection import collection_mutation_evidence


from src.source_failure_schema import (
    HTTP_METHODS, RESPONSE_FIELDS, _INVENTORY_COUNTS, _MUTATION_COUNTS, count, http_status,
)


_DETAIL_PATTERNS = (
    ("missing_location", ("missing_stable_location", "location_missing", "locations were blank",
                          "no valid location", "missing location", "missing requisition locations",
                          "location_shape")),
    ("missing_apply", ("apply_url_missing", "missing_apply", "no official apply",
                       "apply destination", "apply url", "apply link", "application relationship")),
    ("repeated_window", ("repeated_page", "repeated a page", "duplicate stable",
                         "repeated stable", "no new stable", "overlapping_listing_ids")),
    ("collection_mutation", ("collection_changed", "collection changed", "inconsistent_total")),
    ("missing_identity", ("identity_missing", "stable identifier", "stable id", "identity_mismatch",
                          "identity_failure", "identity unproven", "identity did not match")),
    ("inventory_mismatch", ("inventory_accounting", "inventory_total_mismatch", "total_not_reached",
                            "item_failure_outside_inventory")),
    ("safety_limit", ("safety_limit", "maximum_pages", "maximum_results", "budget_exhausted")),
    ("missing_terminal", ("terminal_unproven", "missing terminal", "pagination_unproven",
                          "unproven_empty", "complete atomic collection", "exact atomic collection")),
    ("invalid_response", ("malformed", "schema", "unsupported html", "invalid response",
                          "was not json", "was not valid json")),
)
_OFFSET_FIELDS = ("offset", "startrow", "from", "$skip", "skip")
_PAGE_FIELDS = ("page", "pageNumber", "pageIndex")
def _numeric_position(value: Any) -> int | None:
    if isinstance(value, str) and re.fullmatch(r"[0-9]{1,8}", value):
        value = int(value)
    return count(value)


def _position(fields: Mapping[str, Any]) -> dict[str, Any] | None:
    for kind, keys in (("offset", _OFFSET_FIELDS), ("page", _PAGE_FIELDS)):
        for key in keys:
            value = _numeric_position(fields.get(key))
            if value is not None:
                return {"kind": kind, "value": value}
    return None


def _request_stage(adapter: str, path: str, query: Mapping[str, Any]) -> str:
    lower = path.casefold().rstrip("/")
    if adapter == "adp" and lower.endswith("/content-links/career-center"):
        return "identity"
    if (
        "/job/" in lower or "/job-requisitions/" in lower
        or str(query.get("Page", "")).casefold() == "hrs_app_jbpst_fl"
    ):
        return "detail"
    return "listing"


def _response_structure(response: requests.Response) -> dict[str, Any]:
    headers = response.headers
    mime = headers.get("Content-Type", "").split(";", 1)[0].strip().lower()
    if mime.endswith(("/json", "+json")):
        media = "json"
    elif mime in {"text/html", "application/xhtml+xml"}:
        media = "html"
    elif mime.endswith(("/xml", "+xml")):
        media = "xml"
    else:
        media = "text" if mime.startswith("text/") else "other" if mime else None
    # Read only bytes Requests already materialized. A streamed response stays
    # untouched, including when no body read occurred before the failure.
    cached = vars(response).get("_content")
    shape = None
    fields = []
    if isinstance(cached, bytes):
        head = cached[:512].removeprefix(b"\xef\xbb\xbf").lstrip()
        shape = (
            "object" if head.startswith(b"{") else "array" if head.startswith(b"[")
            else "markup" if head.startswith(b"<") else "scalar" if head
            else "empty" if len(cached) <= 512 else None
        )
        if shape == "object" and len(cached) <= 16_384:
            try:
                parsed = json.loads(cached)
            except (ValueError, RecursionError):
                parsed = None
            if isinstance(parsed, dict):
                fields = [key for key in RESPONSE_FIELDS if key in parsed]
    return {
        "media": media,
        "body_shape": shape,
        "declared_bytes": _numeric_position(headers.get("Content-Length")),
        "fields": fields,
    }


def _exception_kind(exc: BaseException | None) -> str:
    for kind, exception_type in (
        ("http_error", requests.HTTPError), ("timeout", requests.Timeout),
        ("connection_error", requests.ConnectionError), ("request_error", requests.RequestException),
        ("adapter_error", AdapterError),
    ):
        if isinstance(exc, exception_type):
            return kind
    return "none" if exc is None else "unexpected_error"


def _detail(value: Any) -> str:
    text = value[:512].casefold() if isinstance(value, str) else ""
    for code, markers in _DETAIL_PATTERNS:
        if any(marker in text for marker in markers):
            return code
    return "other"


class AcquisitionFailureObservation:
    """Keep only the last HTTP observation and project finalized failure metadata."""

    def __init__(self, adapter: str) -> None:
        self.adapter = adapter
        self.request: dict[str, Any] | None = None

    @contextmanager
    def watch(self, session: Any) -> Iterator[None]:
        if not isinstance(session, requests.Session):
            yield
            return
        send = session.send
        instance_send = vars(session).get("send")
        had_instance_send = "send" in vars(session)

        def observed_send(request: requests.PreparedRequest, **kwargs: Any) -> requests.Response:
            saw_headers = False

            def observe_headers(response: requests.Response, **_: Any) -> None:
                nonlocal saw_headers
                saw_headers = True
                self._observe(response.request or request, response)

            request.register_hook("response", observe_headers)
            try:
                response = send(request, **kwargs)
            except requests.RequestException as exc:
                if exc.response is not None or not saw_headers:
                    self._observe(exc.request or request, exc.response)
                raise
            finally:
                request.deregister_hook("response", observe_headers)
            self._observe(response.request or request, response)
            return response

        session.send = observed_send
        try:
            yield
        finally:
            if had_instance_send:
                session.send = instance_send
            else:
                del session.send

    def _observe(self, request: requests.PreparedRequest, response: requests.Response | None) -> None:
        try:
            url = urlsplit(request.url or "")
            query = {key: values[0] for key, values in parse_qs(url.query).items()} if len(url.query) <= 4096 else {}
            position = _position(query)
            if position is None:
                position = _post_position(request)
            self.request = {
                "stage": _request_stage(self.adapter, url.path, query),
                "method": request.method if request.method in HTTP_METHODS else None,
                "status": http_status(response.status_code) if response is not None else None,
                "position": position,
                "structure": _response_structure(response) if response is not None else None,
            }
        except Exception:
            # Diagnostic extraction cannot replace an adapter response/exception.
            self.request = None

    def failure(
        self,
        metadata: Mapping[str, Any],
        item_failures: tuple[ItemFailure, ...] = (),
        *,
        exc: BaseException | None = None,
        classification: str | None = None,
    ) -> dict[str, Any] | None:
        if metadata.get("scan_complete") or metadata.get("source_health_code") == "healthy_discovery_only":
            return None
        try:
            return self._failure(metadata, item_failures, exc, classification)
        except Exception:
            return None

    def _failure(
        self, metadata: Mapping[str, Any], item_failures: tuple[ItemFailure, ...],
        exc: BaseException | None, classification: str | None,
    ) -> dict[str, Any]:
        request = self.request
        if self.adapter == "browser_rendered_html" and exc is not None:
            # The Playwright collector wraps navigation errors in these fixed
            # messages. Only the numeric status is copied.
            match = re.fullmatch(
                r"Browser-rendered (?:HTTP |(?:authentication required|blocked response) \(HTTP )([1-5][0-9]{2})\)?",
                str(exc),
            )
            request = {"stage": "navigation", "method": None,
                       "status": int(match[1]) if match else None, "position": None, "structure": None}
        if (
            classification in {"rate_limit_wait", "rate_limit_backpressure"}
            and getattr(exc, "response", None) is None
        ):
            request = {"stage": "admission", "method": None, "status": None,
                       "position": None, "structure": None}

        detail = next(
            (code for value in (metadata.get("stop_reason"), metadata.get("scan_completeness_reason"),
                                 str(exc) if exc is not None else None)
             if (code := _detail(value)) != "other"),
            "other",
        )
        rejection = {
            _detail(item.reason) for item in item_failures if item.outcome == "rejected"
        }
        if metadata.get("rejected_record_reason"):
            rejection.add(_detail(metadata["rejected_record_reason"]))
        diagnostics = metadata.get("diagnostics", [])
        if isinstance(diagnostics, list) and metadata.get("rejected_record_count"):
            for item in diagnostics[:60]:
                if isinstance(item, dict):
                    code = _detail(item.get("reason") or item.get("error"))
                    if code in {"missing_location", "missing_apply", "missing_identity", "invalid_response"}:
                        rejection.add(code)
        if not rejection and (metadata.get("rejected_record_count") or metadata.get("rejected_items")):
            rejection.add("other")

        first_mutation = metadata.get("first_traversal_mutation")
        current_mutation = collection_mutation_evidence(metadata)
        boundary = _mutation(first_mutation or current_mutation)
        if boundary and boundary["first_changed_offset"] is None and not metadata.get("collection_restart_count"):
            position = request["position"] if request else None
            if position and position["kind"] == "offset":
                boundary["first_changed_offset"] = position["value"]
        if detail == "other":
            if request and request["stage"] == "admission":
                detail = "admission"
            elif request and request["status"] is not None and request["status"] >= 400:
                detail = "http_failure"
            elif isinstance(exc, requests.RequestException):
                detail = "transport_failure"
            elif boundary:
                detail = "collection_mutation"
            elif metadata.get("source_identity_status") == "failed":
                detail = "missing_identity"
        stages = {
            "missing_identity": "identity", "repeated_window": "pagination",
            "collection_mutation": "pagination", "missing_terminal": "pagination",
            "missing_location": "normalization", "missing_apply": "normalization",
            "inventory_mismatch": "reconciliation",
        }
        return {
            "adapter": self.adapter,
            "stage": stages.get(detail, request["stage"] if request else "unknown"),
            "exception": _exception_kind(exc),
            "detail": detail,
            "http": request,
            "inventory": {key: count(metadata.get(key)) for key in _INVENTORY_COUNTS},
            "rejections": sorted(rejection),
            "mutation": boundary,
            "replacement_mutation": _mutation(current_mutation) if first_mutation else None,
            "restart_count": count(metadata.get("collection_restart_count")) or 0,
        }


def _post_position(request: requests.PreparedRequest) -> dict[str, Any] | None:
    if not (
        request.method == "POST" and isinstance(request.body, (str, bytes)) and len(request.body) <= 4096
        and request.headers.get("Content-Type", "").lower().startswith("application/json")
    ):
        return None
    try:
        payload = json.loads(request.body)
    except (ValueError, RecursionError):
        return None
    return _position(payload) if isinstance(payload, dict) else None


def _mutation(evidence: Any) -> dict[str, Any] | None:
    if not isinstance(evidence, Mapping):
        return None
    return {**{key: count(evidence.get(key)) for key in _MUTATION_COUNTS},
            "total_changed": evidence.get("total_changed") is True}
