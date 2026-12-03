"""Shared evidence helpers for paginating live, mutable job collections."""

from __future__ import annotations

from typing import Any, Callable, Optional
from urllib.parse import parse_qsl, urlparse

from src.scraper.company_careers.models import (
    AdapterOutput,
    AdapterResult,
    JobRecord,
    SourceScanMetadata,
    adapter_exception_metadata,
    clear_source_scan_metadata,
    publish_source_scan_metadata,
    source_scan_metadata,
)
from src.scraper.company_careers.listing_completion import record_terminal_evidence


COLLECTION_CHANGED_REASON = "collection_changed_during_scan"
MAX_COLLECTION_RESTARTS = 1


def fetch_with_mutation_restart(
    session: Any,
    fetch_once: Callable[[], AdapterOutput],
    *,
    fetch_replacement: Optional[Callable[[], AdapterOutput]] = None,
) -> AdapterResult:
    """Return one internally consistent traversal after at most one restart.

    The first traversal is never unioned with the replacement traversal.  A
    replacement can prove completeness only from its own pagination evidence.
    The first traversal's ID set is retained solely as bounded diagnostics.
    """
    first_output = fetch_once()
    first_result = _as_result(first_output, session)
    first_jobs = first_result.jobs
    # Explicit adapter results own their traversal evidence. A stale or
    # absent session sidecar cannot override that result.
    first_metadata = first_result.scan
    if not first_metadata.get("collection_changed_during_scan"):
        return first_result

    first_ids = (
        {item.item_id for item in first_result.inventory_items}
        or {job.job_id for job in first_jobs}
    )
    first_requests = int(first_metadata.get("pages_requested") or 0)
    first_pages = int(first_metadata.get("pages_completed") or 0)
    first_mutation = collection_mutation_evidence(first_metadata)
    clear_source_scan_metadata(session)
    try:
        second_output = (fetch_replacement or fetch_once)()
        second_result = _as_result(second_output, session)
    except Exception as exc:
        metadata = adapter_exception_metadata(exc) or source_scan_metadata(session)
        metadata.update(
            collection_restart_count=MAX_COLLECTION_RESTARTS,
            first_traversal_mutation=first_mutation,
        )
        publish_source_scan_metadata(session, metadata)
        raise
    metadata = (
        second_result.scan if isinstance(second_output, AdapterResult)
        else source_scan_metadata(session)
    )
    metadata.update(
        collection_restart_count=MAX_COLLECTION_RESTARTS,
        first_traversal_mutation=first_mutation,
    )
    second_jobs = second_result.jobs
    second_ids = (
        {item.item_id for item in second_result.inventory_items}
        or {job.job_id for job in second_jobs}
    )
    metadata.update(
        first_traversal_jobs=len(first_jobs),
        first_traversal_pages=first_pages,
        stable_id_set_match_across_restart=first_ids == second_ids,
        stable_ids_added_after_restart=len(second_ids - first_ids),
        stable_ids_removed_after_restart=len(first_ids - second_ids),
        total_pages_requested_across_traversals=(
            first_requests + int(metadata.get("pages_requested") or 0)
        ),
    )
    if metadata.get("collection_changed_during_scan"):
        metadata["collection_retry_exhausted"] = True
        metadata["scan_complete"] = False
        metadata["scan_completeness_reason"] = COLLECTION_CHANGED_REASON
        metadata["stop_reason"] = COLLECTION_CHANGED_REASON
    elif metadata.get("scan_complete"):
        metadata["stabilized_after_collection_retry"] = True
    publish_source_scan_metadata(session, metadata)
    return AdapterResult(
        jobs=second_jobs,
        scan=metadata,
        inventory_items=second_result.inventory_items,
        item_failures=second_result.item_failures,
        capabilities_used=second_result.capabilities_used,
        crawl_mode=second_result.crawl_mode,
        result_authority=second_result.result_authority,
    )


def _as_result(output: AdapterOutput, session: Any) -> AdapterResult:
    if isinstance(output, AdapterResult):
        return output
    return AdapterResult(jobs=list(output), scan=source_scan_metadata(session))


def initialize_mutable_collection(metadata: SourceScanMetadata) -> None:
    """Add deterministic total/overlap evidence without replacing adapter fields."""
    metadata.setdefault("initial_total_available", None)
    metadata.setdefault("minimum_total_observed", None)
    metadata.setdefault("maximum_total_observed", None)
    metadata.setdefault("final_total_observed", None)
    metadata.setdefault("final_total_available", None)
    metadata.setdefault("observed_total_counts", [])
    metadata.setdefault("total_count_changed", False)
    metadata.setdefault("collection_changed_during_scan", False)
    metadata.setdefault("overlapping_jobs_skipped", 0)
    metadata.setdefault("diagnostics", [])
    metadata.setdefault("warnings", [])


def record_total_observation(
    metadata: SourceScanMetadata,
    total: Optional[int],
    *,
    offset: int,
    source_label: str,
) -> bool:
    """Record a valid total hint and return whether it changed from the prior hint."""
    initialize_mutable_collection(metadata)
    if total is None:
        return False

    metadata["authoritative_total_present"] = True

    previous = metadata["final_total_observed"]
    metadata["observed_total_counts"].append(total)
    if metadata["initial_total_available"] is None:
        metadata["initial_total_available"] = total
    metadata["minimum_total_observed"] = (
        total
        if metadata["minimum_total_observed"] is None
        else min(int(metadata["minimum_total_observed"]), total)
    )
    metadata["maximum_total_observed"] = (
        total
        if metadata["maximum_total_observed"] is None
        else max(int(metadata["maximum_total_observed"]), total)
    )
    changed = previous is not None and total != previous
    if changed:
        message = f"{source_label} total job count changed during pagination: {previous} -> {total}"
        metadata["total_count_changed"] = True
        metadata["warnings"].append(message)
        metadata["diagnostics"].append(
            {
                "offset": offset,
                "level": "warning",
                "warning": message,
                "previous_total_available": previous,
                "total_available": total,
            }
        )
        mark_collection_changed(metadata, offset=offset)
    metadata["final_total_observed"] = total
    metadata["final_total_available"] = total
    # Compatibility alias: this is the latest valid hint, not a snapshot promise.
    metadata["total_available"] = total
    return changed


def mark_collection_changed(
    metadata: SourceScanMetadata,
    *,
    offset: Optional[int] = None,
    overlap_count: int = 0,
) -> None:
    """Record evidence that the traversal cannot represent one complete snapshot."""
    initialize_mutable_collection(metadata)
    metadata["collection_changed_during_scan"] = True
    metadata["scan_complete"] = False
    metadata["scan_completeness_reason"] = COLLECTION_CHANGED_REASON
    if offset is not None:
        metadata.setdefault("first_collection_mutation_offset", offset)
    if overlap_count:
        metadata["overlapping_jobs_skipped"] += overlap_count
        metadata["diagnostics"].append(
            {
                "offset": offset,
                "overlapping_jobs_skipped": overlap_count,
            }
        )


def stop_repeated_page_after_total_change(
    metadata: SourceScanMetadata, *, offset: int, count: int
) -> bool:
    """Keep independently observed total drift visible to the restart helper."""
    if not metadata.get("total_count_changed"):
        return False
    mark_collection_changed(metadata, offset=offset, overlap_count=count)
    finish_changed(metadata, terminal_evidence="repeated_page_after_total_change")
    return True


def collection_mutation_evidence(metadata: SourceScanMetadata) -> dict[str, Any] | None:
    """Summarize a changed traversal without retaining IDs or response bodies."""
    if not metadata.get("collection_changed_during_scan"):
        return None
    return {
        "first_changed_offset": metadata.get("first_collection_mutation_offset"),
        "pages_completed": metadata.get("pages_completed"),
        "initial_total": metadata.get("initial_total_available"),
        "minimum_total": metadata.get("minimum_total_observed"),
        "maximum_total": metadata.get("maximum_total_observed"),
        "last_total": metadata.get("final_total_observed"),
        "total_changed": metadata.get("total_count_changed", False),
        "overlapping_ids": metadata.get("overlapping_jobs_skipped", 0),
    }


def finish_terminal(
    metadata: SourceScanMetadata,
    *,
    complete_reason: str,
    stop_reason: Optional[str] = None,
) -> None:
    """Publish terminal evidence without claiming completeness after mutation."""
    terminal = stop_reason or complete_reason
    record_terminal_evidence(
        metadata,
        "terminal_page",
        terminal,
        has_more=False,
        terminal_page_observed=True,
    )
    if metadata.get("collection_changed_during_scan"):
        metadata["terminal_evidence"] = terminal
        metadata["scan_complete"] = False
        metadata["scan_completeness_reason"] = COLLECTION_CHANGED_REASON
        metadata["stop_reason"] = COLLECTION_CHANGED_REASON
        return
    metadata["scan_complete"] = True
    metadata["scan_completeness_reason"] = complete_reason
    metadata["stop_reason"] = terminal


def finish_changed(metadata: SourceScanMetadata, *, terminal_evidence: str) -> None:
    """Retain useful jobs while explicitly blocking absence reconciliation."""
    mark_collection_changed(metadata)
    metadata["terminal_evidence"] = terminal_evidence
    metadata["stop_reason"] = COLLECTION_CHANGED_REASON


def immutable_job_fingerprint(job: JobRecord) -> tuple[Any, ...]:
    """Fingerprint identity-bearing fields while ignoring mutable presentation data."""
    parsed = urlparse(job.url)
    return (
        job.job_id.casefold(),
        job.source.casefold(),
        (parsed.hostname or "").casefold(),
        parsed.path.rstrip("/").casefold(),
        tuple(sorted(parse_qsl(parsed.query, keep_blank_values=True))),
    )
