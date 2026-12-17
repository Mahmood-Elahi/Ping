"""Canonical, fail-closed source-health evaluation.

Adapters collect platform-specific evidence.  This module is the single place
that decides whether that evidence is sufficient for authoritative lifecycle
absence.  Safety budgets are deliberately never terminal evidence.
"""

from __future__ import annotations

from dataclasses import dataclass
from enum import Enum
import re
from typing import Any, MutableMapping, Sequence
from urllib.parse import urlparse


class SourceScanState(str, Enum):
    COMPLETE = "complete"
    INCOMPLETE = "incomplete"
    FAILED = "failed"


class SourceHealthCode(str, Enum):
    HEALTHY = "healthy"
    HYDRATION_DEGRADED = "hydration_degraded"
    COOLDOWN_SKIPPED = "cooldown_skipped"
    SOURCE_UNREACHABLE = "source_unreachable"
    SOURCE_STALE = "source_stale"
    SOURCE_MIGRATION_SUSPECTED = "source_migration_suspected"
    AUTHENTICATION_OR_BLOCK = "authentication_or_block"
    TEMPORARY_UNEXPECTED_RESPONSE = "temporary_unexpected_response"
    IDENTITY_FAILURE = "identity_failure"
    MALFORMED_COLLECTION = "malformed_collection"
    MALFORMED_RECORDS = "malformed_records"
    PAGINATION_UNPROVEN = "pagination_unproven"
    PAGINATION_LOOP = "pagination_loop"
    SAFETY_LIMIT_REACHED = "safety_limit_reached"
    COLLECTION_CHANGED = "collection_changed"
    TERMINAL_CONTRADICTION = "terminal_contradiction"
    AUTHORITATIVE_TOTAL_NOT_REACHED = "authoritative_total_not_reached"
    UNPROVEN_EMPTY = "unproven_empty"
    PROVIDER_CAP_REQUIRES_PARTITION = "provider_cap_requires_partition"
    UNSPLITTABLE_PARTITION = "unsplittable_partition"
    PARTITION_INCOMPLETE = "partition_incomplete"
    PARTITION_CONTRADICTION = "partition_contradiction"
    HEALTHY_DISCOVERY_ONLY = "healthy_discovery_only"


def can_reconcile_absence(
    *,
    inventory_authority: Any,
    status: str,
    scan_complete: bool,
    scan_state: str,
    source_health_code: str,
    source_activation_state: str,
    result_authority: Any,
    inventory_complete: bool,
    safety_limit_reached: bool,
    collection_changed_during_scan: bool,
    source_identity_status: str,
    pagination_evidence_conflicting: bool,
    pagination_evidence_malformed: bool,
) -> bool:
    """The single lifecycle gate for source/scope absence reconciliation."""
    authority = getattr(inventory_authority, "value", inventory_authority)
    result = getattr(result_authority, "value", result_authority)
    return bool(
        str(authority).casefold() == "authoritative"
        and status in {"fetched", "fetched_no_matching_roles"}
        and scan_complete
        and scan_state == SourceScanState.COMPLETE.value
        and source_health_code
        in {SourceHealthCode.HEALTHY.value, SourceHealthCode.HYDRATION_DEGRADED.value}
        and source_activation_state == "active"
        and str(result).casefold() == "authoritative_inventory"
        and inventory_complete
        and not safety_limit_reached
        and not collection_changed_during_scan
        and str(source_identity_status).casefold() in {"validated", "verified"}
        and not pagination_evidence_conflicting
        and not pagination_evidence_malformed
    )


_COMPLETE_COLLECTION_REASONS = {
    "complete_collection_response",
    "proven_structured_collection",
}
_TERMINAL_PAGE_REASONS = {
    "natural_terminal_page",
    "explicit_terminal_page",
    "validated_html_terminal",
    "validated_browser_terminal",
    "all_search_terms_terminal",
    "no_next_page",
    "configured_next_link_absent",
    "validated_terminal_empty_page",
}
_LOOP_REASONS = {
    "repeated_page",
    "no_new_stable_ids",
    "repeated_cursor",
    "repeated_stable_ids",
    "cursor_not_advancing",
    "page_number_ignored",
}


def finalize_source_scan(
    metadata: MutableMapping[str, Any],
    *,
    jobs_collected: int,
    inventory_items_collected: int | None = None,
    unreadable_items: int = 0,
    rejected_items: int = 0,
    failed: bool = False,
    failure_code: str | None = None,
    activation_state: str = "active",
    inventory_authority: Any = "authoritative",
) -> MutableMapping[str, Any]:
    """Normalize adapter evidence and enforce the authoritative boundary.

    This function may downgrade an adapter's claim, but never upgrades an
    unproven claim except when an explicitly authoritative total exactly equals
    the validated inventory.  The normalized ``scan_state`` is what lifecycle
    consumers should persist and inspect.
    """
    jobs_collected = max(0, int(jobs_collected))
    inventory_count = (
        jobs_collected
        if inventory_items_collected is None
        else max(0, int(inventory_items_collected))
    )
    unreadable_items = max(0, int(unreadable_items))
    rejected_items = max(0, int(rejected_items))
    metadata["jobs_collected"] = jobs_collected
    metadata["inventory_items_collected"] = inventory_count
    metadata["hydrated_items"] = jobs_collected
    metadata["unreadable_items"] = unreadable_items
    metadata["rejected_items"] = rejected_items
    metadata["hydration_complete"] = not (unreadable_items or rejected_items)
    metadata["source_activation_state"] = str(activation_state or "active")
    configured_authority = str(
        getattr(inventory_authority, "value", inventory_authority) or "authoritative"
    ).casefold()
    if configured_authority not in {"authoritative", "discovery_only"}:
        raise ValueError(f"unsupported inventory authority: {configured_authority}")
    metadata["inventory_authority"] = configured_authority
    original_complete = bool(metadata.get("scan_complete"))
    original_reason = str(metadata.get("scan_completeness_reason") or "")
    original_stop_reason = str(metadata.get("stop_reason") or "")

    if failed:
        metadata["scan_complete"] = False
        metadata["scan_state"] = SourceScanState.FAILED.value
        metadata["source_health_code"] = _failure_health_code(
            failure_code or str(metadata.get("stop_reason") or "")
        ).value
        _normalize_started_stop_reason(
            metadata,
            jobs_collected,
            failure_reason=metadata["source_health_code"],
        )
        if metadata["source_health_code"] == SourceHealthCode.IDENTITY_FAILURE.value:
            metadata["source_identity_status"] = "failed"
        metadata["inventory_complete"] = False
        metadata["positive_inventory_usable"] = False
        return metadata

    _normalize_started_stop_reason(metadata, jobs_collected)
    _normalize_legacy_terminal_evidence(metadata, inventory_count)
    _reconcile_provisional_terminal(metadata, inventory_count)
    code = _completion_contradiction(metadata, inventory_count)
    identity_status = str(
        metadata.get("source_identity_status") or "unproven"
    ).casefold()
    if (
        configured_authority == "discovery_only"
        and identity_status not in {"validated", "verified"}
    ):
        # Positive-only inventory still needs positive attribution authority.
        # A bounded or structurally valid response cannot supply that authority
        # merely because records were parsed from the configured endpoint.
        code = SourceHealthCode.IDENTITY_FAILURE
    if (
        code is None
        and metadata.get("scan_complete")
        and identity_status not in {"validated", "verified"}
    ):
        code = SourceHealthCode.IDENTITY_FAILURE
        metadata["scan_complete"] = False
        metadata["scan_completeness_reason"] = code.value
        metadata["stop_reason"] = code.value
    discovery_hard_failure = bool(
        configured_authority == "discovery_only"
        and code
        in {
            SourceHealthCode.IDENTITY_FAILURE,
            SourceHealthCode.MALFORMED_COLLECTION,
            SourceHealthCode.MALFORMED_RECORDS,
            SourceHealthCode.UNPROVEN_EMPTY,
        }
    )
    if discovery_hard_failure:
        metadata["scan_complete"] = False
        metadata["scan_state"] = SourceScanState.FAILED.value
        metadata["inventory_complete"] = False
        metadata["source_health_code"] = code.value
        metadata["positive_inventory_usable"] = False
        return metadata
    discovery_expected_partial = bool(
        configured_authority == "discovery_only"
        and str(activation_state or "active").casefold() == "active"
        and identity_status in {"validated", "verified"}
        and (jobs_collected > 0 or _valid_empty_evidence(metadata))
        and code
        in {
            None,
            SourceHealthCode.PAGINATION_UNPROVEN,
            SourceHealthCode.PAGINATION_LOOP,
            SourceHealthCode.SAFETY_LIMIT_REACHED,
            SourceHealthCode.COLLECTION_CHANGED,
            SourceHealthCode.TERMINAL_CONTRADICTION,
            SourceHealthCode.AUTHORITATIVE_TOTAL_NOT_REACHED,
            SourceHealthCode.PROVIDER_CAP_REQUIRES_PARTITION,
            SourceHealthCode.UNSPLITTABLE_PARTITION,
            SourceHealthCode.PARTITION_INCOMPLETE,
            SourceHealthCode.PARTITION_CONTRADICTION,
        }
    )
    if discovery_expected_partial:
        metadata["scan_complete"] = False
        metadata["scan_completeness_reason"] = "discovery_only_no_absence_authority"
        metadata["inventory_complete"] = False
        metadata["positive_inventory_usable"] = jobs_collected > 0
        metadata["scan_state"] = SourceScanState.INCOMPLETE.value
        metadata["source_health_code"] = SourceHealthCode.HEALTHY_DISCOVERY_ONLY.value
        return metadata
    if str(activation_state or "active").casefold() != "active":
        code = code or SourceHealthCode.PAGINATION_UNPROVEN
        metadata["scan_complete"] = False
        metadata["scan_completeness_reason"] = "source_not_authoritative"
        metadata["stop_reason"] = "source_not_authoritative"
    elif code is not None:
        metadata["scan_complete"] = False
        preserve_adapter_reason = (
            not original_complete
            and original_reason
            not in {"adapter_completeness_not_proven", "not_established", "safety_limit_reached"}
        )
        metadata["scan_completeness_reason"] = (
            original_reason if preserve_adapter_reason else code.value
        )
        if preserve_adapter_reason and original_stop_reason:
            metadata["stop_reason"] = original_stop_reason
        elif not str(metadata.get("stop_reason") or "").strip() or metadata.get(
            "stop_reason"
        ) in _COMPLETE_COLLECTION_REASONS | _TERMINAL_PAGE_REASONS | {
            "reported_total_reached",
            "total_jobs_reached",
            "validated_zero_jobs",
        }:
            metadata["stop_reason"] = code.value

    if metadata.get("scan_complete"):
        metadata["scan_state"] = SourceScanState.COMPLETE.value
        metadata["source_health_code"] = (
            SourceHealthCode.HYDRATION_DEGRADED.value
            if unreadable_items
            else SourceHealthCode.HEALTHY.value
        )
        metadata["inventory_complete"] = True
        # Independently proven terminal evidence supersedes a coincident budget.
        metadata["safety_limit_reached"] = False
    else:
        metadata["scan_state"] = SourceScanState.INCOMPLETE.value
        metadata["inventory_complete"] = False
        metadata["source_health_code"] = (
            code or _incomplete_health_code(metadata, inventory_count)
        ).value
    metadata["positive_inventory_usable"] = bool(
        jobs_collected > 0
        and metadata["source_health_code"]
        not in {
            SourceHealthCode.IDENTITY_FAILURE.value,
            SourceHealthCode.MALFORMED_COLLECTION.value,
            SourceHealthCode.MALFORMED_RECORDS.value,
            SourceHealthCode.PAGINATION_LOOP.value,
        }
    )
    return metadata


def _reconcile_provisional_terminal(
    metadata: MutableMapping[str, Any], jobs_collected: int
) -> None:
    """Promote only a fully processed authoritative EOF past a provisional cap."""
    if metadata.get("scan_complete") or not metadata.get("safety_limit_reached"):
        return
    if str(metadata.get("scan_completeness_reason") or "") != "safety_limit_reached":
        return
    if metadata.get("terminal_page_fully_processed") is not True:
        return
    if not _independent_terminal_evidence(metadata, jobs_collected):
        return
    if any(
        (
            int(metadata.get("rejected_record_count") or 0) > 0,
            int(metadata.get("malformed_records") or 0) > 0,
            metadata.get("repeated_page"),
            metadata.get("repeated_stable_ids"),
            metadata.get("duplicate_ids"),
            metadata.get("total_count_changed"),
            metadata.get("collection_changed_during_scan"),
            metadata.get("has_more") is True,
            metadata.get("next_url_present") is True,
            metadata.get("next_cursor_present") is True,
            metadata.get("next_page") is not None,
        )
    ):
        return
    metadata["scan_complete"] = True
    metadata["scan_completeness_reason"] = "validated_terminal_page"
    metadata["safety_limit_reached"] = False


def _normalize_started_stop_reason(
    metadata: MutableMapping[str, Any],
    jobs_collected: int,
    *,
    failure_reason: str | None = None,
) -> None:
    """Never describe a scan with observed progress as not started."""
    if str(metadata.get("stop_reason") or "").strip() != "not_started":
        return
    progress = (
        int(metadata.get("requests_started") or 0),
        int(metadata.get("pages_requested") or 0),
        int(metadata.get("pages_completed") or 0),
        int(metadata.get("jobs_normalized") or 0),
        jobs_collected,
    )
    if not any(value > 0 for value in progress):
        return

    if failure_reason and failure_reason != SourceHealthCode.SOURCE_UNREACHABLE.value:
        metadata["stop_reason"] = failure_reason
        return
    completeness_reason = str(metadata.get("scan_completeness_reason") or "").strip()
    if completeness_reason not in {
        "",
        "adapter_completeness_not_proven",
        "not_established",
    }:
        metadata["stop_reason"] = completeness_reason
        return
    metadata["stop_reason"] = "adapter_error_after_progress"


def _normalize_legacy_terminal_evidence(
    metadata: MutableMapping[str, Any], jobs_collected: int
) -> None:
    """Make existing reviewed adapter contracts explicit in diagnostics."""
    reason = str(metadata.get("scan_completeness_reason") or "")
    stop_reason = str(metadata.get("stop_reason") or "")
    total = metadata.get("total_available")

    # A matching count cannot erase a negative stop or prove that a
    # truncated last page was processed. Keep the adapter's evidence intact.
    if metadata.get("declared_listing_total") is not None:
        total = metadata["total_available"] = metadata["declared_listing_total"]
        metadata["authoritative_total_present"] = True
    if not metadata.get("scan_complete") and reason not in {
        "", "adapter_completeness_not_proven", "not_established", "safety_limit_reached",
        "reported_total_reached", "total_jobs_reached", "browser_exhaustion_not_proven",
    }:
        return
    if stop_reason in _LOOP_REASONS or reason in _LOOP_REASONS:
        return
    if metadata.get("safety_limit_reached") and (
        reason != "safety_limit_reached" or metadata.get("terminal_page_fully_processed") is not True
    ):
        return
    terminal_count = _terminal_accounted_count(metadata, jobs_collected)
    if (
        metadata.get("authoritative_total_present")
        and _valid_total(total)
        and int(total) == terminal_count
    ):
        metadata["terminal_evidence_type"] = "authoritative_total"
        metadata["terminal_evidence_value"] = int(total)
        if metadata.get("has_more") is not True:
            metadata["has_more"] = False
        metadata["terminal_page_observed"] = True
        metadata["scan_complete"] = True
        metadata["safety_limit_reached"] = False
        metadata["scan_completeness_reason"] = "reported_total_reached"
        metadata["stop_reason"] = "reported_total_reached"
    elif reason == "reported_total_reached" or stop_reason == "total_jobs_reached":
        if _valid_total(total) and int(total) == terminal_count:
            metadata["authoritative_total_present"] = True
            metadata["terminal_evidence_type"] = "authoritative_total"
            metadata["terminal_evidence_value"] = int(total)
            if metadata.get("has_more") is not True:
                metadata["has_more"] = False
            metadata["terminal_page_observed"] = True
            metadata["scan_complete"] = True
    elif reason in _COMPLETE_COLLECTION_REASONS or stop_reason in _COMPLETE_COLLECTION_REASONS:
        metadata["terminal_evidence_type"] = "complete_collection_response"
        metadata["terminal_evidence_value"] = reason or stop_reason
        metadata["complete_collection_response"] = True
    elif reason in _TERMINAL_PAGE_REASONS or stop_reason in _TERMINAL_PAGE_REASONS:
        metadata["terminal_evidence_type"] = metadata.get(
            "terminal_evidence_type"
        ) or "terminal_page"
        metadata["terminal_evidence_value"] = metadata.get(
            "terminal_evidence_value"
        ) or reason or stop_reason
        metadata["terminal_page_observed"] = True
    elif stop_reason == "validated_zero_jobs" and jobs_collected == 0:
        metadata["terminal_evidence_type"] = "validated_empty_collection"
        metadata["terminal_evidence_value"] = 0
        metadata["complete_collection_response"] = True
        metadata["terminal_page_observed"] = True


def _completion_contradiction(
    metadata: MutableMapping[str, Any], jobs_collected: int
) -> SourceHealthCode | None:
    reason = str(metadata.get("stop_reason") or "").casefold()
    identity_status = str(metadata.get("source_identity_status") or "").casefold()
    if metadata.get("host_remained_approved") is False or identity_status == "failed" or (
        metadata.get("identity_required")
        and identity_status not in {"validated", "verified"}
    ):
        return SourceHealthCode.IDENTITY_FAILURE
    if metadata.get("collection_changed_during_scan") or metadata.get(
        "total_count_changed"
    ):
        return SourceHealthCode.COLLECTION_CHANGED
    accounted = metadata.get("terminal_accounted_items")
    if accounted is not None and (type(accounted) is not int or accounted < jobs_collected):
        return SourceHealthCode.MALFORMED_COLLECTION
    if metadata.get("pagination_evidence_malformed"):
        return SourceHealthCode.MALFORMED_COLLECTION
    if metadata.get("pagination_evidence_conflicting"):
        return SourceHealthCode.TERMINAL_CONTRADICTION
    if (reason in _LOOP_REASONS or metadata.get("scan_completeness_reason") in _LOOP_REASONS
            or any(metadata.get(key) for key in ("repeated_page", "repeated_stable_ids", "duplicate_ids"))):
        return SourceHealthCode.PAGINATION_LOOP
    if (metadata.get("terminal_page_fully_processed") is False or metadata.get("html_truncated")
            or metadata.get("response_truncated")):
        return SourceHealthCode.SAFETY_LIMIT_REACHED
    if (
        metadata["rejected_items"]
        or int(metadata.get("rejected_record_count") or 0) > 0
        or int(metadata.get("malformed_records") or 0) > 0
    ):
        return SourceHealthCode.MALFORMED_RECORDS
    if metadata.get("scan_complete") and (
        metadata["jobs_collected"] + metadata["unreadable_items"]
        != metadata["inventory_items_collected"]
    ):
        return SourceHealthCode.MALFORMED_RECORDS
    # A validation harness stopping before the next request is not evidence
    # about the source.  Keep any continuation/total diagnostics, but classify
    # the outcome by the artificial safety bound that actually stopped it.
    if reason == "canary_budget_reached":
        return SourceHealthCode.SAFETY_LIMIT_REACHED
    if (
        metadata.get("has_more") is True
        or metadata.get("next_url_present") is True
        or metadata.get("next_cursor_present") is True
        or metadata.get("next_page") is not None
    ):
        return SourceHealthCode.TERMINAL_CONTRADICTION

    total = metadata.get("total_available")
    if metadata.get("authoritative_total_present"):
        if not _valid_total(total):
            return SourceHealthCode.MALFORMED_COLLECTION
        if _terminal_accounted_count(metadata, jobs_collected) != int(total):
            return SourceHealthCode.AUTHORITATIVE_TOTAL_NOT_REACHED

    if metadata.get("scope_unproven") and (metadata.get("scan_complete") or reason == "query_scope_unproven"):
        return SourceHealthCode.IDENTITY_FAILURE
    if not metadata.get("scan_complete"):
        return None
    if jobs_collected == 0 and not _valid_empty_evidence(metadata):
        return SourceHealthCode.UNPROVEN_EMPTY
    if not _has_terminal_evidence(metadata, jobs_collected):
        return SourceHealthCode.PAGINATION_UNPROVEN
    if metadata.get("safety_limit_reached"):
        return SourceHealthCode.SAFETY_LIMIT_REACHED
    return None


def _has_terminal_evidence(metadata: MutableMapping[str, Any], jobs_collected: int) -> bool:
    evidence_type = str(metadata.get("terminal_evidence_type") or "").strip()
    if not evidence_type:
        return False
    if evidence_type == "authoritative_total":
        total = metadata.get("total_available")
        return _valid_total(total) and int(total) == _terminal_accounted_count(
            metadata, jobs_collected
        )
    return bool(
        metadata.get("terminal_page_observed")
        or metadata.get("complete_collection_response")
        or metadata.get("has_more") is False
        or metadata.get("next_url_present") is False
        or metadata.get("next_cursor_present") is False
        or metadata.get("disabled_next_control")
        or metadata.get("explicit_final_page")
    )


def _independent_terminal_evidence(
    metadata: MutableMapping[str, Any], jobs_collected: int
) -> bool:
    return _has_terminal_evidence(metadata, jobs_collected) and not any(
        (
            metadata.get("pagination_evidence_malformed"),
            metadata.get("pagination_evidence_conflicting"),
            metadata.get("collection_changed_during_scan"),
        )
    )


def _valid_empty_evidence(metadata: MutableMapping[str, Any]) -> bool:
    total = metadata.get("total_available")
    return bool(
        (metadata.get("authoritative_total_present") and total == 0)
        or metadata.get("complete_collection_response")
        or (
            metadata.get("terminal_page_observed")
            and str(metadata.get("terminal_evidence_type") or "").strip()
        )
    )


def _terminal_accounted_count(
    metadata: MutableMapping[str, Any], fallback: int
) -> int:
    """Return provider-declared raw accounting only when it is well formed.

    Some providers report raw postings while lifecycle inventory is keyed by a
    requisition identity.  A duplicate requisition and a deterministically
    rejected posting still count toward traversal of that raw provider total.
    """
    value = metadata.get("terminal_accounted_items")
    if isinstance(value, bool) or not isinstance(value, int) or value < fallback:
        return fallback
    return value


def _incomplete_health_code(
    metadata: MutableMapping[str, Any], jobs_collected: int
) -> SourceHealthCode:
    reason = " ".join(
        str(metadata.get(field) or "")
        for field in ("stop_reason", "scan_completeness_reason")
    ).casefold()
    if any(token in reason for token in _LOOP_REASONS):
        return SourceHealthCode.PAGINATION_LOOP
    if "migration" in reason:
        return SourceHealthCode.SOURCE_MIGRATION_SUSPECTED
    if "stale" in reason or re.search(r"\b(?:404|410)\b", reason):
        return SourceHealthCode.SOURCE_STALE
    if "block" in reason or "auth" in reason or "login" in reason:
        return SourceHealthCode.AUTHENTICATION_OR_BLOCK
    if "identity" in reason:
        return SourceHealthCode.IDENTITY_FAILURE
    if ("partition_transport_failure" in reason or "partition_transient_http" in reason
            or reason.startswith("rate_limit")):
        return SourceHealthCode.TEMPORARY_UNEXPECTED_RESPONSE
    if "unsplittable_partition" in reason:
        return SourceHealthCode.UNSPLITTABLE_PARTITION
    if "provider_cap" in reason:
        return SourceHealthCode.PROVIDER_CAP_REQUIRES_PARTITION
    if "partition_contradiction" in reason:
        return SourceHealthCode.PARTITION_CONTRADICTION
    if (
        "safety" in reason
        or "maximum_" in reason
        or "max_" in reason
        or "budget" in reason
        or "depth_limit" in reason
        or "count_limit" in reason
    ):
        return SourceHealthCode.SAFETY_LIMIT_REACHED
    if "partition" in reason:
        return SourceHealthCode.PARTITION_INCOMPLETE
    if jobs_collected == 0:
        return SourceHealthCode.UNPROVEN_EMPTY
    return SourceHealthCode.PAGINATION_UNPROVEN


def _failure_health_code(value: str) -> SourceHealthCode:
    lowered = str(value or "").casefold()
    if (
        "migration" in lowered
        or "official careers page did not link the configured" in lowered
        or "official careers page no longer links the configured" in lowered
    ):
        return SourceHealthCode.SOURCE_MIGRATION_SUSPECTED
    if "stale" in lowered or "unresolved" in lowered or re.search(r"\b(?:404|410)\b", lowered):
        return SourceHealthCode.SOURCE_STALE
    if "block" in lowered or "auth" in lowered or "login" in lowered or "captcha" in lowered:
        return SourceHealthCode.AUTHENTICATION_OR_BLOCK
    if lowered == "adapter_schema_mismatch":
        return SourceHealthCode.MALFORMED_COLLECTION
    if "identity" in lowered or "mismatch" in lowered:
        return SourceHealthCode.IDENTITY_FAILURE
    if any(
        token in lowered
        for token in (
            "malformed record",
            "duplicate stable",
            "duplicate job",
            "canonical job url",
            "stable requisition id",
        )
    ):
        return SourceHealthCode.MALFORMED_RECORDS
    if "malformed" in lowered or "schema" in lowered or "unsupported" in lowered:
        return SourceHealthCode.MALFORMED_COLLECTION
    if any(
        token in lowered
        for token in ("safety limit", "response size", "byte limit", "too large")
    ):
        return SourceHealthCode.SAFETY_LIMIT_REACHED
    if lowered in {"rate_limited", "rate_limit_wait", "rate_limit_backpressure"}:
        return SourceHealthCode.TEMPORARY_UNEXPECTED_RESPONSE
    if "unexpected_upstream_http" in lowered or re.search(r"\bhttp 202\b", lowered):
        return SourceHealthCode.TEMPORARY_UNEXPECTED_RESPONSE
    return SourceHealthCode.SOURCE_UNREACHABLE


def _valid_total(value: Any) -> bool:
    return isinstance(value, int) and not isinstance(value, bool) and value >= 0


@dataclass(frozen=True)
class SourceResponseAssessment:
    accepted: bool
    health_code: SourceHealthCode
    original_url: str
    final_url: str
    final_host: str
    redirect_count: int
    host_remained_approved: bool
    reason: str


def record_listing_route(metadata, response, endpoint):
    """Bind a reviewed listing to its actual HTTPS route on every page.

    Provider code still validates the tenant, scope and item contract. None of
    these fixed listing protocols supports redirects or missing destinations.
    """
    from src.scraper.company_careers.models import AdapterError

    final = getattr(response, "url", None)
    requested = urlparse(str(endpoint))
    actual = urlparse(str(final or ""))
    if not final:
        metadata["host_remained_approved"] = False
        metadata["source_identity_status"] = "unproven"
        return
    if (requested.scheme != "https" or not requested.hostname or requested.username is not None
            or (actual.scheme, actual.netloc, actual.path) !=
            (requested.scheme, requested.netloc, requested.path)
            or (requested.query and actual.query != requested.query
                and not actual.query.startswith(requested.query + "&"))
            or actual.params != requested.params
            or getattr(response, "history", ()) or actual.fragment):
        metadata.update(host_remained_approved=False, source_identity_status="failed")
        raise AdapterError("Listing response identity mismatch or unreviewed redirect")
    if metadata.get("host_remained_approved") is not False:
        metadata.update(host_remained_approved=True, source_identity_status="validated",
                        final_host=actual.hostname, final_url=final)


def record_source_response_assessment(
    metadata: MutableMapping[str, Any], assessment: SourceResponseAssessment
) -> None:
    """Persist bounded redirect/identity evidence in the canonical scan row."""
    metadata.update(
        original_configured_url=assessment.original_url,
        final_url=assessment.final_url,
        final_host=assessment.final_host,
        redirect_count=assessment.redirect_count,
        host_remained_approved=assessment.host_remained_approved,
        source_identity_status="validated" if assessment.accepted else "failed",
        source_response_health_code=assessment.health_code.value,
        source_response_reason=assessment.reason,
    )


def assess_source_response(
    *,
    configured_url: str,
    final_url: str,
    status_code: int,
    allowed_hosts: Sequence[str],
    body_prefix: str = "",
    redirect_count: int = 0,
    required_markers: Sequence[str] = (),
) -> SourceResponseAssessment:
    """Classify a bounded HTTP response without trusting redirects or HTTP 200."""
    original = urlparse(str(configured_url or ""))
    final = urlparse(str(final_url or configured_url or ""))
    final_host = (final.hostname or "").casefold()
    approved = {
        str(host).strip().casefold() for host in allowed_hosts if str(host).strip()
    }
    if original.hostname:
        approved.add(original.hostname.casefold())
    host_ok = bool(final_host) and any(
        final_host == host or final_host.endswith("." + host) for host in approved
    )
    lowered = str(body_prefix or "")[:20_000].casefold()

    def result(accepted: bool, code: SourceHealthCode, reason: str) -> SourceResponseAssessment:
        return SourceResponseAssessment(
            accepted=accepted,
            health_code=code,
            original_url=str(configured_url or ""),
            final_url=str(final_url or configured_url or ""),
            final_host=final_host,
            redirect_count=max(0, int(redirect_count)),
            host_remained_approved=host_ok,
            reason=reason,
        )

    if status_code in {404, 410}:
        return result(False, SourceHealthCode.SOURCE_STALE, f"HTTP {status_code}")
    if status_code in {401, 403, 407, 429, 451}:
        return result(False, SourceHealthCode.AUTHENTICATION_OR_BLOCK, f"HTTP {status_code}")
    if status_code == 202:
        return result(
            False,
            SourceHealthCode.TEMPORARY_UNEXPECTED_RESPONSE,
            "HTTP 202 did not return the reviewed synchronous collection contract",
        )
    if status_code < 200 or status_code >= 300:
        return result(False, SourceHealthCode.SOURCE_UNREACHABLE, f"HTTP {status_code}")
    if not host_ok:
        return result(
            False,
            SourceHealthCode.SOURCE_MIGRATION_SUSPECTED,
            "redirect left the approved source-host contract",
        )
    if redirect_count and final.path.rstrip("/") in {"", "/home", "/careers"} and original.path.rstrip("/") not in {
        "",
        "/home",
        "/careers",
    }:
        return result(False, SourceHealthCode.SOURCE_STALE, "redirect ended at a generic landing page")
    if any(
        marker in lowered
        for marker in (
            "sign in to continue",
            "log in to continue",
            "access denied",
            "captcha",
            "cf-chl-",
            "verify you are human",
        )
    ):
        return result(False, SourceHealthCode.AUTHENTICATION_OR_BLOCK, "login or block page replaced the collection")
    missing = [marker for marker in required_markers if marker.casefold() not in lowered]
    if missing:
        return result(False, SourceHealthCode.IDENTITY_FAILURE, "required source identity marker is absent")
    if not lowered.strip() and not required_markers:
        return result(False, SourceHealthCode.UNPROVEN_EMPTY, "HTTP 200 did not prove a collection")
    return result(True, SourceHealthCode.HEALTHY, "response remained inside the reviewed source contract")
