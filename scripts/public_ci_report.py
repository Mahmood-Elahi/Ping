"""Bounded public-safe reporting for the production GitHub Actions run.

The operational child process still sends ordinary stdout and stderr to a
private runner log.  This module provides the only public channel: versioned
JSON-lines events with fixed schemas, bounded numbers, allowlisted enums, and
single-line company names.  The CI wrapper validates the same schema again
before displaying anything.
"""

from __future__ import annotations

from datetime import datetime, timezone
import json
import os
import re
import threading
import time
import unicodedata
from contextlib import contextmanager
from pathlib import Path
from typing import Any, Iterator, Mapping

from src.acquisition_report_schema import (
    ACQUISITION_IDENTITY_VERSION, ACQUISITION_VERSION, POST_COUNTS, SOURCE_COUNTS,
    WORKDAY_FACET_LABELS, WORKDAY_MAX_REPORTED_FACETS, WORKDAY_RECOVERY_COUNTS,
)
from src.source_failure_schema import valid_failure


PUBLIC_REPORT_PATH_VARIABLE = "PING_PUBLIC_REPORT_PATH"
REPORT_VERSION = 1
MAX_EVENT_BYTES = 4096
MAX_EVENTS = 2048
MAX_WORKDAY_EVENTS = 8192
MAX_COUNT = 100_000_000
MAX_DURATION_SECONDS = 172_800.0
MAX_COMPANY_NAME_LENGTH = 120

STAGE_LABELS = {
    "configuration": "Configuration",
    "supabase_initialization": "Supabase initialization",
    "journal_check": "Synchronization journal check",
    "journal_freeze": "Synchronization journal freeze",
    "lifecycle_state_retrieval": "Lifecycle-state retrieval",
    "google_sheets_initialization": "Google Sheets initialization",
    "company_scanning": "Company scanning",
    "job_ranking": "Job ranking",
    "supabase_synchronization": "Supabase synchronization",
    "source_health_persistence": "Source health persistence",
    "dashboard_data_retrieval": "Dashboard-data retrieval",
    "google_sheets_publication": "Google Sheets publication",
    "publication_status_persistence": "Publication-status persistence",
}
STAGE_STATUSES = frozenset({"started", "succeeded", "failed", "skipped"})
SCAN_STATUSES = frozenset({"complete", "incomplete", "failed"})
COVERAGE_HEALTH = frozenset({"healthy", "degraded", "failed", "unknown"})
FAILURE_CATEGORIES = frozenset(
    {
        "authentication_failure",
        "configuration_error",
        "connection_failure",
        "http_client_failure",
        "http_server_failure",
        "integration_access_failure",
        "internal_failure",
        "invalid_response",
        "rate_limited",
        "timeout",
        "unknown_failure",
    }
)
FAILURE_LABELS = {
    "authentication_failure": "authentication failure",
    "configuration_error": "configuration error",
    "connection_failure": "connection failure",
    "http_client_failure": "HTTP client failure",
    "http_server_failure": "HTTP server failure",
    "integration_access_failure": "integration access failure",
    "internal_failure": "internal failure",
    "invalid_response": "invalid response",
    "rate_limited": "rate limited",
    "timeout": "timeout",
    "unknown_failure": "unclassified failure",
}
SCAN_REASONS = frozenset(
    {
        "access_blocked",
        "browser_failure",
        "collection_changed",
        "complete",
        "cooldown_skipped",
        "discovery_only",
        "http_client_failure",
        "http_server_failure",
        "incomplete_other",
        "inventory_accounting_failure",
        "invalid_response",
        "manual_review_required",
        "missing_terminal_evidence",
        "network_failure",
        "pagination_safety_limit",
        "rate_limited",
        "rate_limit_backpressure",
        "rate_limit_wait",
        "scan_failure_other",
        "source_identity_failure",
        "source_unreachable",
        "timeout",
        "transient_http_failure",
        "unsupported_source",
        "workday_recovery_deferred",
        "workday_recovery_identity_unavailable",
    }
)
SCAN_REASON_LABELS = {
    "access_blocked": "access blocked",
    "browser_failure": "browser collection failure",
    "collection_changed": "collection changed during scan",
    "complete": "authoritative completion established",
    "cooldown_skipped": "source cooldown active",
    "discovery_only": "discovery-only source; no absence authority",
    "http_client_failure": "HTTP client failure",
    "http_server_failure": "HTTP server failure",
    "incomplete_other": "completion not established",
    "inventory_accounting_failure": "inventory accounting mismatch",
    "invalid_response": "invalid or malformed response",
    "manual_review_required": "manual review required",
    "missing_terminal_evidence": "missing terminal evidence",
    "network_failure": "network failure",
    "pagination_safety_limit": "pagination safety limit reached",
    "rate_limited": "rate limited",
    "rate_limit_backpressure": "Workday request deferred after cross-host throttling",
    "rate_limit_wait": "Workday host cooldown active",
    "scan_failure_other": "unclassified scan failure",
    "source_identity_failure": "source identity validation failed",
    "source_unreachable": "source unreachable",
    "timeout": "timeout",
    "transient_http_failure": "transient HTTP failure",
    "unsupported_source": "unsupported source",
    "workday_recovery_deferred": "Workday cooldown recovery deferred",
    "workday_recovery_identity_unavailable": "Workday recovery requires an authoritative identity binding",
}
WORKDAY_LANE_REASONS = {
    "workday_lane_board_post_estimate": "estimated Workday board size exceeds remaining POST budget",
    "workday_lane_board_time_estimate": "estimated Workday board runtime exceeds remaining time",
    "workday_lane_deadline": "Workday lane deadline reached",
    "workday_lane_host_cooldown": "Workday host cooldown active",
    "workday_lane_pause_budget": "Workday provider pause cannot fit the waiting allowance",
    "workday_lane_post_budget": "Workday lane physical POST budget used",
    "workday_lane_probe_429_stop": "Workday recovery stopped after four physical 429s",
    "workday_lane_recovery_reserve": "Workday reserved the remaining warm POST slots for rotating recovery",
    "workday_lane_probe_budget": "Workday recovery physical POST budget used",
    "workday_lane_unmetered_route": "Workday refused a POST outside the metered listing route",
    "workday_lane_unverified_identity": "Workday board lacks an authoritative identity contract",
    "workday_lane_worker_exit": "Workday worker ended before reporting this source",
}
SCAN_REASONS = SCAN_REASONS.union(WORKDAY_LANE_REASONS)
SCAN_REASON_LABELS.update(WORKDAY_LANE_REASONS)

_EVENT_FIELDS = {
    "run_start": frozenset({"v", "type", "configured_companies"}),
    "stage": frozenset(
        {"v", "type", "stage", "status", "failure_category", "duration_seconds"}
    ),
    "company": frozenset(
        {"v", "type", "name", "status", "jobs_fetched", "jobs_retained", "reason"}
    ),
    "source_cooldown": frozenset({"v", "type", "name", "cooldown_until", "consecutive_transient_failures"}),
    "scan_summary": frozenset(
        {
            "v",
            "type",
            "configured_companies",
            "attempted_companies",
            "complete_companies",
            "incomplete_companies",
            "failed_companies",
            "jobs_fetched",
            "normalized_jobs",
            "retained_jobs",
            "coverage_health",
            "scan_runtime_seconds",
        }
    ),
    "ranking_summary": frozenset({"v", "type", "final_ranked_jobs"}),
    "sync_summary": frozenset(
        {
            "v",
            "type",
            "inserted",
            "updated",
            "unchanged",
            "missing_incremented",
            "closed",
        }
    ),
    "sheets_summary": frozenset(
        {"v", "type", "new_jobs", "active_jobs", "companies"}
    ),
    "run_summary": frozenset({"v", "type", "runtime_seconds"}),
    "acquisition_summary": frozenset(
        {"v", "type", "acquisition_version", "scan_finished", "all_sources", "workday", "workday_listing_posts"}
    ),
    "authoritative_coverage": frozenset(
        {
            "v", "type", "configured_sources", "authoritative_sources",
            "rolling_authoritative_sources", "configured_workday", "authoritative_workday",
            "rolling_authoritative_workday",
        }
    ),
}

_TRIAL_FLAGS = {
    "evaluated", "candidate_retained", "worker_ready", "enumeration_observed",
    "authoritative_complete", "partial_inventory", "additional_429", "stronger_provider_restriction",
}
_TRIAL_TIMESTAMPS = {
    "pause_activated_at", "pause_until", "provider_hold_until", "blocking_hold_until",
    "eligible_at", "readiness_deadline", "phase_deadline", "response_hold_until",
}
_TRIAL_DURATIONS = {"wait_seconds", "execution_headroom_seconds", "phase_elapsed_seconds"}
_TRIAL_SUPERVISOR_STOPS = (
    "expired_resumption_window", "serialization_failure", "spawn_failure", "worker_protocol_failure",
    "request_watchdog", "phase_deadline", "request_budget_exhausted",
)
_TRIAL_STOPS = (
    *_TRIAL_SUPERVISOR_STOPS, "not_evaluated", "reviewed_board_absent", "identity_or_fingerprint_mismatch",
    "reviewed_board_already_contacted", "persistent_source_cooldown", "reviewed_board_not_admitted",
    "host_cooldown", "no_qualifying_cross_host_pause", "not_deferred_solely_by_cross_host_pause",
    "no_reviewed_candidate_retained", "resumption_window_used", "provider_restriction",
    "insufficient_execution_headroom", "worker_readiness_failure", "worker_eligibility_failure",
    "worker_dispatch_expired", "additional_http_429", "stronger_provider_restriction",
    "authoritative_completion", "partial_inventory", "worker_result", "worker_result_unavailable",
)
_WORKDAY_TRAVERSAL_POSTS = ("root_posts", "listing_posts", "partition_posts", "validation_posts")
_WORKDAY_FACET_COUNTS = (
    "values", "memberships", "recursive_children", "minimum_posts", "estimated_posts",
    "minimum_states",
)
_WORKDAY_LEAF_COUNTS = ("leaves", "pages", "rows", "single_page_leaves", "unique_rows")
_WORKDAY_FIELDS = {
    "workday_queue": {"source", "name", "queue", "position"},
    "workday_identity_exclusion": {"source", "name"},
    "workday_result": {"source", "outcome", "reason", "cooldown_until"},
    "workday_traversal": {
        "source", "traversal", *_WORKDAY_TRAVERSAL_POSTS, "physical_posts",
        "duplicate_rows", "mutation_restart", "collection_changed",
    },
    "workday_partition_decision": {
        "source", "traversal", "node", "depth", "parent_rows", "available_posts",
        "available_states", "omitted_candidates", "candidates",
    },
    "workday_partition_leaves": {"source", "traversal", *_WORKDAY_LEAF_COUNTS},
    "workday_partition_cost": {
        "source", "traversal", "node", "depth", "physical_posts", "budget_used", "states", "completed_leaves",
    },
    "workday_post": {
        "source", "host_id", "sequence", "start_seconds", "gap_seconds", "host_gap_seconds",
        "latency_seconds", "status", "retry_after", "retry_after_seconds", "cooldown_until",
    },
    "workday_deferral": {"source", "host_id", "reason", "cooldown_until", "hold_seconds"},
    "workday_post_pause_trial": (
        _TRIAL_FLAGS | _TRIAL_TIMESTAMPS | _TRIAL_DURATIONS |
        {"source", "dispatch_grants", "observed_posts", "supervisor_stop", "stopping_reason"}
    ),
}
WORKDAY_EVENT_TYPES = frozenset(_WORKDAY_FIELDS)
_HOST_ID = re.compile(r"[0-9a-f]{16}")


def _safe_count(value: Any) -> int | None:
    if isinstance(value, bool) or not isinstance(value, int):
        return None
    return value if 0 <= value <= MAX_COUNT else None


_EIGHTFOLD_TERMINAL_STOPS = {"total_jobs_reached", "validated_zero_jobs"}
_EIGHTFOLD_BOUND_STOPS = {"maximum_pages_reached", "maximum_results_reached"}
_EIGHTFOLD_ADAPTER_STOPS = _EIGHTFOLD_TERMINAL_STOPS | _EIGHTFOLD_BOUND_STOPS | {
    "not_started", "collection_changed_during_scan",
    "pagination_ended_before_reported_total", "short_page_before_reported_total",
    "duplicate_stable_ids", "repeated_page", "conflicting_repeated_job_id", "no_new_stable_ids",
}
_EIGHTFOLD_SCANNER_STOPS = _EIGHTFOLD_ADAPTER_STOPS | {
    "cooldown_active", "reported_total_reached",
    "adapter_error_after_progress", "post_filter_safety_limit_reached",
    "source_not_authoritative", "identity_failure", "terminal_contradiction",
    "malformed_collection", "malformed_records", "pagination_unproven", "pagination_loop",
    "authoritative_total_not_reached", "authentication_or_block",
    "temporary_unexpected_response", "source_stale", "source_migration_suspected",
    "safety_limit_reached", "unproven_empty", "collection_changed",
    "duplicate_inventory_ids", "item_failure_outside_inventory", "inventory_accounting_mismatch",
}
_EIGHTFOLD_TOTALS = {"first_page_total", "last_observed_total", "positions_walked"}
_EIGHTFOLD_COUNTS = {"normalized_jobs", "pages_requested", "pages_completed", "get_attempts", "overlapping_ids"}
_EIGHTFOLD_BUDGET = {
    "normal_pages", "normal_jobs", "adaptive_extra_pages", "listing_only_extra_pages",
    "absolute_pages", "absolute_jobs", "shared_pages_at_start", "attempts_per_page",
}
_EIGHTFOLD_EFFECTIVE = {"effective_pages", "effective_jobs"}
_EIGHTFOLD_TRAVERSAL = _EIGHTFOLD_TOTALS | _EIGHTFOLD_COUNTS | {
    "mutated", "first_mutation", "page_anomaly", "stop_reason", "terminal_detail",
    "interrupted_stage", "budget",
}
_EIGHTFOLD_EVENT = {
    "v", "type", "name", "initial", "replacement", "restarted", "enumeration_complete",
    "inventory_items", "jobs_collected", "jobs_retained", "stop_reason",
    "coverage", "absence_authority",
}


def _valid_eightfold_traversal(item: Any) -> bool:
    if not isinstance(item, dict) or item.keys() not in (
        _EIGHTFOLD_TRAVERSAL, _EIGHTFOLD_TRAVERSAL | {"expansion"},
    ):
        return False
    if any(_safe_count(item[key]) is None for key in _EIGHTFOLD_COUNTS) or any(
        item[key] is not None and _safe_count(item[key]) is None for key in _EIGHTFOLD_TOTALS
    ):
        return False
    budget = item["budget"]
    if not isinstance(budget, dict) or budget.keys() != _EIGHTFOLD_BUDGET | _EIGHTFOLD_EFFECTIVE:
        return False
    if any(_safe_count(budget[key]) is None for key in _EIGHTFOLD_BUDGET) or any(
        budget[key] is not None and _safe_count(budget[key]) is None for key in _EIGHTFOLD_EFFECTIVE
    ):
        return False
    if not (
        1 <= budget["normal_pages"] <= 5
        and budget["normal_jobs"] == 10 * budget["normal_pages"]
        and 0 <= budget["shared_pages_at_start"] <= budget["absolute_pages"] <= 1_000
        and budget["normal_pages"] <= budget["absolute_pages"]
        and budget["adaptive_extra_pages"] <= budget["listing_only_extra_pages"] <= 1_000
        and budget["normal_jobs"] <= budget["absolute_jobs"] <= 20_000
        and 1 <= budget["attempts_per_page"] <= 2
        and item["pages_completed"] <= item["pages_requested"] <= budget["shared_pages_at_start"]
        and item["pages_requested"] <= item["get_attempts"] <= item["pages_requested"] * budget["attempts_per_page"]
    ):
        return False
    if item["pages_completed"]:
        if any(item[key] is None for key in _EIGHTFOLD_TOTALS) or not (
            item["normalized_jobs"] <= item["positions_walked"] <= 10 * item["pages_completed"]
            and item["overlapping_ids"] <= item["positions_walked"]
            and budget["effective_pages"] is not None
            and budget["normal_pages"] <= budget["effective_pages"] <= budget["absolute_pages"]
            and budget["effective_jobs"] is not None
            and budget["normal_jobs"] <= budget["effective_jobs"] <= budget["absolute_jobs"]
        ):
            return False
    elif any(item[key] is not None for key in _EIGHTFOLD_TOTALS) or any(
        budget[key] is not None for key in _EIGHTFOLD_EFFECTIVE
    ) or item["normalized_jobs"] or item["overlapping_ids"]:
        return False
    if (
        type(item["mutated"]) is not bool
        or not isinstance(item["stop_reason"], str)
        or item["stop_reason"] not in _EIGHTFOLD_ADAPTER_STOPS
        or item["terminal_detail"] not in (
            None, "collection_mutation_detected", "repeated_page_after_total_change",
            "total_jobs_reached", "validated_zero_jobs", "no_new_stable_ids",
            "maximum_results_reached", "maximum_pages_reached",
            "pagination_ended_before_reported_total", "short_page_before_reported_total",
        )
        or item["interrupted_stage"] not in (None, "request", "response_validation", "normalization")
    ):
        return False
    if item["terminal_detail"] is not None and (
        not item["mutated"] or item["stop_reason"] != "collection_changed_during_scan"
    ):
        return False
    mutation = item["first_mutation"]
    if item["mutated"]:
        if not isinstance(mutation, dict) or mutation.keys() != {
            "offset", "invariant", "previous_total", "observed_total",
        } or not _valid_eightfold_offset(mutation["offset"], item["pages_completed"]):
            return False
        if mutation["invariant"] == "reported_total_changed":
            if any(_safe_count(mutation[key]) is None for key in ("previous_total", "observed_total")) or (
                mutation["previous_total"] == mutation["observed_total"]
            ):
                return False
        elif not (
            mutation["invariant"] == "overlapping_stable_ids" and item["overlapping_ids"] > 0
            and mutation["previous_total"] is None and mutation["observed_total"] is None
        ):
            return False
    elif mutation is not None or item["overlapping_ids"] or item["first_page_total"] != item["last_observed_total"]:
        return False
    anomaly = item["page_anomaly"]
    if anomaly is not None and not (
        isinstance(anomaly, dict) and anomaly.keys() == {"kind", "offset", "count"}
        and anomaly["kind"] in ("duplicate_stable_ids", "repeated_page", "conflicting_repeated_job_id")
        and _valid_eightfold_offset(anomaly["offset"], item["pages_completed"])
        and _safe_count(anomaly["count"]) is not None and 1 <= anomaly["count"] <= 10
    ):
        return False
    return "expansion" not in item or _valid_eightfold_expansion(item)


def _valid_eightfold_offset(value: Any, pages: int) -> bool:
    return _safe_count(value) is not None and value % 10 == 0 and value < 10 * pages


def _valid_eightfold_expansion(item: dict[str, Any]) -> bool:
    from src.scraper.company_careers.adapters.eightfold import (
        PAGE_SIZE, _collection_changed_at_decision, _terminal_expansion,
    )
    from src.scraper.company_careers.listing_completion import AdaptiveListingCompletion

    decision: dict[str, Any] = {}
    budget = item["budget"]
    if item["pages_completed"]:
        # PCSx can only continue past full pages. Cumulative positions are
        # therefore the last parsed page's offset plus its position count.
        policy = AdaptiveListingCompletion(
            normal_request_budget=budget["normal_pages"],
            normal_job_budget=budget["normal_jobs"],
            adaptive_request_allowance=budget["adaptive_extra_pages"],
            hard_request_ceiling=budget["absolute_pages"],
            hard_job_ceiling=budget["absolute_jobs"],
            allow_listing_only_second_stage=True,
            listing_only_second_stage_request_allowance=budget["listing_only_extra_pages"],
        )
        decision["collection_changed_during_scan"] = _collection_changed_at_decision(item)
        policy.record_decision(
            decision, item["last_observed_total"], PAGE_SIZE,
            requests_completed=item["pages_completed"], results_observed=item["positions_walked"],
        )
        if (
            budget["effective_pages"] != decision["effective_listing_request_ceiling"]
            or budget["effective_jobs"] != decision["effective_listing_job_ceiling"]
        ):
            return False

    expansion = item["expansion"]
    expected = _terminal_expansion(item, decision)
    if not isinstance(expansion, dict) or expansion.keys() != expected.keys():
        return False
    if type(expansion["shared_pages_constrained"]) is not bool:
        return False
    for key in ("projected_pages", "first_stage", "listing_only"):
        if item["pages_completed"] and expansion[key] is None:
            expected[key] = None
    if expansion["projected_pages"] is None and item["pages_completed"] and any(
        expansion[key] is not None for key in ("first_stage", "listing_only")
    ):
        return False
    return (
        (expansion["projected_pages"] is None or _safe_count(expansion["projected_pages"]) is not None)
        and expansion == expected
    )


def _eightfold_enumeration(value: Mapping[str, Any], final: Mapping[str, Any]) -> bool | None:
    from src.scraper.company_careers.acquisition_reporting import enumeration_completed

    # Replay the adapter evidence, rather than the scanner's finalized stop
    # label. In particular, reported_total_reached and total_jobs_reached are
    # two labels for the same successful observation at different layers.
    total = final["last_observed_total"]
    metadata = {
        "stop_reason": final["stop_reason"],
        "total_available": total,
        "authoritative_total_present": total is not None,
        "collection_changed_during_scan": final["mutated"],
        "safety_limit_reached": any(
            reason in _EIGHTFOLD_BOUND_STOPS for reason in (final["stop_reason"], final["terminal_detail"])
        ),
        "pagination_evidence_malformed": value["stop_reason"] in {
            "duplicate_inventory_ids", "item_failure_outside_inventory", "inventory_accounting_mismatch",
        },
    }
    return enumeration_completed(metadata, final["normalized_jobs"])


def _validate_eightfold_terminal(value: Mapping[str, Any]) -> dict[str, Any] | None:
    if value.keys() != _EIGHTFOLD_EVENT or type(value["v"]) is not int:
        return None
    name = _safe_company_name(value["name"])
    if name is None or any(char in name for char in "/:\\`<>"):
        return None
    if (
        value["coverage"] not in ("complete", "incomplete", "failed")
        or type(value["absence_authority"]) is not bool
        or not isinstance(value["stop_reason"], str)
        or value["stop_reason"] not in _EIGHTFOLD_SCANNER_STOPS
        or _safe_count(value["jobs_retained"]) is None
    ):
        return None
    initial, replacement = value["initial"], value["replacement"]
    enumeration = value["enumeration_complete"]
    if initial is None:
        if any(value[key] is not None for key in (
            "replacement", "restarted", "inventory_items", "jobs_collected", "enumeration_complete",
        )):
            return None
    elif (
        not _valid_eightfold_traversal(initial)
        or (enumeration is not None and type(enumeration) is not bool)
        or value["restarted"] is not (replacement is not None)
        or any(_safe_count(value[key]) is None for key in ("inventory_items", "jobs_collected"))
    ):
        return None
    elif replacement is not None and (
        not initial["mutated"] or not _valid_eightfold_traversal(replacement)
        or ("expansion" in initial) != ("expansion" in replacement)
        or replacement["budget"]["shared_pages_at_start"]
        != initial["budget"]["shared_pages_at_start"] - initial["pages_requested"]
    ):
        return None
    complete = value["coverage"] == "complete"
    if (value["absence_authority"] and not complete) or (complete and enumeration is not True):
        return None
    final = replacement or initial
    if final is not None:
        expected = _eightfold_enumeration(value, final)
        # Older receipts collapsed missingness to false. Retain that wire
        # compatibility only for the shape that preceded expansion telemetry.
        legacy_false = "expansion" not in final and enumeration is False and expected is None
        if enumeration is not expected and not legacy_false:
            return None
        if enumeration is True and (
            final["stop_reason"] not in _EIGHTFOLD_TERMINAL_STOPS
            or final["last_observed_total"] is None
            or (final["stop_reason"] == "validated_zero_jobs") != (final["last_observed_total"] == 0)
            or final["page_anomaly"] is not None or final["interrupted_stage"] is not None
            or value["stop_reason"] in _EIGHTFOLD_BOUND_STOPS
            or (
                value["stop_reason"] in _EIGHTFOLD_TERMINAL_STOPS
                and value["stop_reason"] != final["stop_reason"]
            )
        ):
            return None
        if complete and (
            value["stop_reason"] not in _EIGHTFOLD_TERMINAL_STOPS | {"reported_total_reached"}
            or value["inventory_items"] != final["normalized_jobs"]
            or value["jobs_collected"] != value["inventory_items"]
        ):
            return None
        if value["jobs_retained"] > value["jobs_collected"]:
            return None
    return {**value, "name": name}


def _safe_duration(value: Any) -> float | None:
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        return None
    return round(float(value), 3) if 0 <= value <= MAX_DURATION_SECONDS else None


def _safe_company_name(value: Any) -> str | None:
    if not isinstance(value, str):
        return None
    name = unicodedata.normalize("NFC", value).strip()
    if not name or len(name) > MAX_COMPANY_NAME_LENGTH:
        return None
    if any(unicodedata.category(character) in {"Cc", "Cf", "Cs"} for character in name):
        return None
    if "\r" in name or "\n" in name:
        return None
    return name


def _safe_timestamp(value: Any) -> str | None:
    if not isinstance(value, str) or len(value) > 35:
        return None
    try:
        deadline = datetime.fromisoformat(value)
        if deadline.tzinfo is not None:
            return deadline.astimezone(timezone.utc).isoformat()
    except (OverflowError, ValueError):
        pass
    return None


def _validate_workday_partition_decision(event: dict[str, Any]) -> dict[str, Any] | None:
    if any(not _safe_count(event[key]) for key in ("traversal", "node", "depth", "parent_rows")):
        return None
    if any(_safe_count(event[key]) is None for key in ("available_posts", "available_states", "omitted_candidates")):
        return None
    candidates = event["candidates"]
    if not isinstance(candidates, list) or len(candidates) > WORKDAY_MAX_REPORTED_FACETS:
        return None
    selected = 0
    feasible = 0
    for candidate in candidates:
        if not isinstance(candidate, dict) or set(candidate) != {
            "dimension", "rejection", "selected", *_WORKDAY_FACET_COUNTS,
        }:
            return None
        label = candidate["dimension"]
        if not isinstance(label, str) or (
            label not in WORKDAY_FACET_LABELS and not re.fullmatch(r"sha256:[0-9a-f]{16}", label)
        ):
            return None
        rejected = candidate["rejection"]
        if (
            rejected not in (None, "depth", "states", "requests")
            or not isinstance(candidate["selected"], bool)
            or any(_safe_count(candidate[key]) is None for key in _WORKDAY_FACET_COUNTS)
            or candidate["values"] < 2
            or candidate["recursive_children"] > candidate["values"]
            or candidate["memberships"] < event["parent_rows"]
            or candidate["estimated_posts"] < candidate["minimum_posts"]
            or (rejected is None and (
                candidate["minimum_posts"] > event["available_posts"]
                or candidate["minimum_states"] > event["available_states"]
            ))
            or (candidate["selected"] and rejected is not None)
        ):
            return None
        selected += int(candidate["selected"])
        feasible += int(rejected is None)
    return event if selected == bool(feasible) else None


def _validate_workday_event(event_type: str, event: dict[str, Any]) -> dict[str, Any] | None:
    if set(event) != _WORKDAY_FIELDS[event_type] | {"v", "type"}:
        return None
    if event_type == "workday_post_pause_trial":
        return _validate_workday_trial(event)
    if not _safe_count(event["source"]):
        return None
    if event_type == "workday_partition_decision":
        return _validate_workday_partition_decision(event)
    if event_type == "workday_partition_cost":
        if not _safe_count(event["traversal"]) or any(_safe_count(event[field]) is None for field in (
            "node", "depth", "physical_posts", "budget_used", "states", "completed_leaves",
        )) or event["depth"] < 1 or event["completed_leaves"] > event["states"]:
            return None
        return event
    if event_type == "workday_partition_leaves":
        if (not _safe_count(event["traversal"])
                or any(_safe_count(event[field]) is None for field in _WORKDAY_LEAF_COUNTS)
                or not event["single_page_leaves"] <= event["leaves"] <= event["pages"] <= event["rows"]
                or event["unique_rows"] > event["rows"]):
            return None
        return event
    if event_type == "workday_traversal":
        counts = (*_WORKDAY_TRAVERSAL_POSTS, "traversal", "physical_posts", "duplicate_rows")
        if any(_safe_count(event[field]) is None for field in counts):
            return None
        if not all(isinstance(event[field], bool) for field in ("mutation_restart", "collection_changed")):
            return None
        if (
            event["traversal"] < 1
            or event["mutation_restart"] and event["traversal"] < 2
            or event["root_posts"] > 1
            or event["validation_posts"] > 1
            or event["physical_posts"] != sum(event[field] for field in _WORKDAY_TRAVERSAL_POSTS)
        ):
            return None
        return event
    if event_type == "workday_identity_exclusion":
        name = _safe_company_name(event["name"])
        return {**event, "name": name} if name is not None else None
    if event_type == "workday_queue":
        name = _safe_company_name(event["name"])
        if name is None or not _safe_count(event["position"]):
            return None
        if event["queue"] not in ("staged", "shared", "recovery_overflow"):
            return None
        event["name"] = name
        return event

    if event["cooldown_until"] is not None:
        event["cooldown_until"] = _safe_timestamp(event["cooldown_until"])
        if event["cooldown_until"] is None:
            return None
    if event_type == "workday_result":
        if event["outcome"] == "skipped":
            if event["reason"] not in (
                "cooldown_active", "workday_recovery_deferred",
                "workday_recovery_identity_unavailable", *WORKDAY_LANE_REASONS,
            ):
                return None
            if event["reason"] == "workday_recovery_identity_unavailable" and event["cooldown_until"] is not None:
                return None
        elif event["outcome"] not in ("complete", "incomplete", "failed") or event["reason"] is not None:
            return None
        return event

    host_id = event["host_id"]
    if not isinstance(host_id, str) or not _HOST_ID.fullmatch(host_id):
        return None
    if event_type == "workday_deferral":
        if event["reason"] == "cross_host_pause":
            event["hold_seconds"] = _safe_duration(event["hold_seconds"])
            if event["hold_seconds"] is None or event["cooldown_until"] is not None:
                return None
        elif event["reason"] not in ("source_429", "host_cooldown") or (
            event["cooldown_until"] is None or event["hold_seconds"] is not None
        ):
            return None
        return event

    if not _safe_count(event["sequence"]):
        return None
    status = event["status"]
    if status is not None and (not _safe_count(status) or not 100 <= status <= 599):
        return None
    for field in ("start_seconds", "latency_seconds", "gap_seconds", "host_gap_seconds"):
        if event[field] is None and field in ("gap_seconds", "host_gap_seconds"):
            continue
        event[field] = _safe_duration(event[field])
        if event[field] is None:
            return None
    delay = event["retry_after_seconds"]
    if event["retry_after"] == "parsed":
        if type(delay) not in (int, float) or not 0 <= delay <= 999_999_999_999:
            return None
        event["retry_after_seconds"] = round(delay, 3)
    elif event["retry_after"] not in ("missing", "invalid", "out_of_range") or delay is not None:
        return None
    if status not in {429, 503} and event["cooldown_until"] is not None:
        return None
    return event


def _validate_workday_trial(event: dict[str, Any]) -> dict[str, Any] | None:
    if event["source"] is not None and not _safe_count(event["source"]):
        return None
    if any(type(event[field]) is not bool for field in _TRIAL_FLAGS):
        return None
    if (
        event["stopping_reason"] not in _TRIAL_STOPS
        or event["supervisor_stop"] not in (None, *_TRIAL_SUPERVISOR_STOPS)
        or event["evaluated"] == (event["stopping_reason"] == "not_evaluated")
    ):
        return None
    grants, posts = _safe_count(event["dispatch_grants"]), _safe_count(event["observed_posts"])
    if grants is None or posts is None or not 0 <= posts <= grants <= 2:
        return None
    if (
        event["authoritative_complete"] and event["partial_inventory"]
        or grants and not event["worker_ready"]
        or event["worker_ready"] and not event["candidate_retained"]
        or event["candidate_retained"] and (not event["evaluated"] or event["source"] is None)
    ):
        return None
    for fields, validate in ((_TRIAL_TIMESTAMPS, _safe_timestamp), (_TRIAL_DURATIONS, _safe_duration)):
        for field in fields:
            if event[field] is not None:
                event[field] = validate(event[field])
                if event[field] is None:
                    return None
    return event


def _valid_acquisition_summary(event: dict[str, Any]) -> bool:
    version = event.get("acquisition_version")
    fields = _EVENT_FIELDS["acquisition_summary"]
    if version == ACQUISITION_IDENTITY_VERSION:
        fields = fields | {"workday_recovery"}
    if (
        type(version) is not int
        or version not in (ACQUISITION_VERSION, ACQUISITION_IDENTITY_VERSION)
        or event.keys() != fields
        or type(event["scan_finished"]) is not bool
    ):
        return False
    for group in ("all_sources", "workday"):
        counts = event[group]
        if not isinstance(counts, dict) or counts.keys() != set(SOURCE_COUNTS):
            return False
        if any(value is not None and _safe_count(value) is None for value in counts.values()):
            return False
        if any(counts[key] is None for key in (
            "configured", "represented", "authoritative_complete", "internally_deferred",
            "recovery_overflow", "stored_cooldown", "provider_hold", "other_internal_deferral",
        )):
            return False
        configured, represented = counts["configured"], counts["represented"]
        if represented > configured or (event["scan_finished"] and represented != configured):
            return False
        if any(value is not None and value > configured for value in counts.values()):
            return False
        if counts["authoritative_complete"] > represented:
            return False
        selected, invoked = counts["selected"], counts["adapter_invoked"]
        enumerated = counts["enumeration_completed"]
        confirmed, unknown = counts["enumeration_confirmed"], counts["enumeration_unavailable"]
        if selected is None:
            if any(value is not None for value in (invoked, enumerated, confirmed, unknown)):
                return False
        elif not (
            invoked is not None and confirmed is not None and unknown is not None
            and confirmed + unknown <= invoked <= selected <= configured
            and enumerated == (None if unknown else confirmed)
        ):
            return False
    all_sources, workday = event["all_sources"], event["workday"]
    if any(
        workday[key] is not None and all_sources[key] is not None and workday[key] > all_sources[key]
        for key in SOURCE_COUNTS
    ):
        return False
    posts = event["workday_listing_posts"]
    if version == ACQUISITION_IDENTITY_VERSION and not _valid_workday_recovery(
        event["workday_recovery"], workday, posts, finished=event["scan_finished"],
    ):
        return False
    if posts is None:
        return True
    return (
        isinstance(posts, dict)
        and posts.keys() == set(POST_COUNTS)
        and all(_safe_count(value) is not None for value in posts.values())
        and workday["adapter_invoked"] is not None
        and posts["sources"] <= min(workday["adapter_invoked"], posts["requests"])
        and posts["http_429"] <= posts["provider_failures"] <= posts["http_responses"]
        and posts["http_responses"] + posts["unresolved"] <= posts["requests"]
        and posts["transport_failures"] + posts["unresolved"] <= posts["requests"]
        and posts["http_responses"] + posts["transport_failures"] + posts["unresolved"] >= posts["requests"]
        and bool(posts["requests"]) == bool(posts["sources"])
    )


def _valid_workday_recovery(recovery: Any, workday: dict, posts: Any, *, finished: bool) -> bool:
    if not isinstance(recovery, dict) or recovery.keys() != set(WORKDAY_RECOVERY_COUNTS):
        return False
    if any(_safe_count(recovery[key]) is None for key in WORKDAY_RECOVERY_COUNTS[:-1]):
        return False
    blocked, eligible, admitted, overflow, contacted = (
        recovery[key] for key in WORKDAY_RECOVERY_COUNTS
    )
    if posts is None:
        if contacted is not None:
            return False
    elif (
        not isinstance(posts, dict)
        or _safe_count(posts.get("sources")) is None
        or _safe_count(contacted) is None
        or contacted > min(admitted, posts["sources"])
    ):
        return False
    selected = workday["selected"]
    return (
        selected is not None
        and eligible == admitted + overflow
        and admitted <= selected
        and blocked + overflow == workday["configured"] - selected
        and workday["recovery_overflow"] <= overflow
        and (not finished or (
            workday["recovery_overflow"] == overflow
            and workday["internally_deferred"] >= blocked + overflow
        ))
    )


def validate_public_event(value: Any) -> dict[str, Any] | None:
    """Return a canonical event or ``None`` without echoing rejected input."""

    if not isinstance(value, Mapping) or value.get("v") != REPORT_VERSION:
        return None
    event_type = value.get("type")
    if not isinstance(event_type, str):
        return None
    if event_type in WORKDAY_EVENT_TYPES:
        return _validate_workday_event(event_type, dict(value))
    if event_type == "acquisition_summary":
        event = dict(value)
        return event if _valid_acquisition_summary(event) else None
    if event_type == "eightfold_terminal":
        return _validate_eightfold_terminal(value)
    if event_type == "source_failure":
        if frozenset(value) != {"v", "type", "name", "evidence"} or not valid_failure(value["evidence"]):
            return None
        name = _safe_company_name(value["name"])
        return {**value, "name": name} if name is not None else None
    expected_fields = _EVENT_FIELDS.get(event_type)
    if expected_fields is None or frozenset(value) != expected_fields:
        return None
    event = dict(value)

    count_fields = expected_fields - {
        "v",
        "type",
        "stage",
        "status",
        "failure_category",
        "duration_seconds",
        "name",
        "reason",
        "coverage_health",
        "cooldown_until",
        "scan_runtime_seconds",
        "runtime_seconds",
    }
    for field in count_fields:
        count = _safe_count(event[field])
        if count is None:
            return None
        event[field] = count

    if event_type == "stage":
        if event["stage"] not in STAGE_LABELS or event["status"] not in STAGE_STATUSES:
            return None
        category = event["failure_category"]
        duration = event["duration_seconds"]
        if event["status"] == "failed":
            if category not in FAILURE_CATEGORIES:
                return None
        elif category is not None:
            return None
        if event["status"] == "started":
            if duration is not None:
                return None
        else:
            duration = _safe_duration(duration)
            if duration is None:
                return None
            event["duration_seconds"] = duration
    elif event_type == "company":
        name = _safe_company_name(event["name"])
        if name is None or event["status"] not in SCAN_STATUSES:
            return None
        if event["reason"] not in SCAN_REASONS:
            return None
        if event["status"] == "complete" and event["reason"] != "complete":
            return None
        if event["status"] != "complete" and event["reason"] == "complete":
            return None
        event["name"] = name
    elif event_type == "source_cooldown":
        name = _safe_company_name(event["name"])
        canonical = _safe_timestamp(event["cooldown_until"])
        if name is None or canonical is None:
            return None
        # The public renderer emits only a regenerated UTC timestamp.
        event["cooldown_until"] = canonical
        event["name"] = name
    elif event_type == "scan_summary":
        if event["coverage_health"] not in COVERAGE_HEALTH:
            return None
        duration = _safe_duration(event["scan_runtime_seconds"])
        if duration is None:
            return None
        event["scan_runtime_seconds"] = duration
        attempted = event["attempted_companies"]
        states = (
            event["complete_companies"]
            + event["incomplete_companies"]
            + event["failed_companies"]
        )
        if attempted > event["configured_companies"] or states != attempted:
            return None
        if event["retained_jobs"] > event["normalized_jobs"]:
            return None
    elif event_type == "run_summary":
        duration = _safe_duration(event["runtime_seconds"])
        if duration is None:
            return None
        event["runtime_seconds"] = duration
    elif event_type == "authoritative_coverage":
        if not (
            event["authoritative_sources"] <= event["rolling_authoritative_sources"] <= event["configured_sources"]
            and event["authoritative_workday"] <= event["rolling_authoritative_workday"] <= event["configured_workday"]
            and event["authoritative_workday"] <= event["authoritative_sources"]
            and event["rolling_authoritative_workday"] <= event["rolling_authoritative_sources"]
            and event["configured_workday"] <= event["configured_sources"]
        ):
            return None
    return event


def classify_scan_reason(result: Any) -> str:
    """Map authoritative result diagnostics to a fixed public reason code."""

    status = str(getattr(result, "scan_health", "failed") or "failed").casefold()
    if status == "complete":
        return "complete"
    stop_reason = getattr(result, "stop_reason", None)
    if stop_reason in WORKDAY_LANE_REASONS:
        return stop_reason
    tokens = " ".join(
        str(getattr(result, field, "") or "").casefold()
        for field in (
            "source_health_code",
            "transport_failure",
            "scan_completeness_reason",
            "stop_reason",
            "error_type",
        )
    )
    for deferred in ("workday_recovery_deferred", "workday_recovery_identity_unavailable",
                     "rate_limit_backpressure", "rate_limit_wait"):
        if deferred in tokens.split():
            return deferred
    if "cooldown" in tokens:
        return "cooldown_skipped"
    if "discovery_only" in tokens or "healthy_discovery_only" in tokens:
        return "discovery_only"
    if "timeout" in tokens or "timed_out" in tokens:
        return "timeout"
    if "429" in tokens or "rate_limit" in tokens:
        return "rate_limited"
    if "safety_limit" in tokens or "requires_partition" in tokens or "max_page" in tokens:
        return "pagination_safety_limit"
    if "collection_changed" in tokens or "mutation" in tokens:
        return "collection_changed"
    if "manual_review" in tokens:
        return "manual_review_required"
    if "not_implemented" in tokens or "unsupported" in tokens:
        return "unsupported_source"
    if any(marker in tokens for marker in ("authentication", "blocked", "captcha", "challenge")):
        return "access_blocked"
    if "browser" in tokens:
        return "browser_failure"
    if "transient_upstream_http" in tokens:
        return "transient_http_failure"
    if "identity" in tokens or "redirect" in tokens or "host_mismatch" in tokens:
        return "source_identity_failure"
    if any(marker in tokens for marker in ("inventory", "hydration", "item_failure", "accounting")):
        return "inventory_accounting_failure"
    if any(marker in tokens for marker in ("malformed", "schema", "invalid_response", "unexpected_response")):
        return "invalid_response"
    if any(marker in tokens for marker in ("terminal", "pagination_unproven", "unproven_empty", "not_established", "exhaustion_not_proven")):
        return "missing_terminal_evidence"
    if any(marker in tokens for marker in ("http_5", "http 5", "server_error")):
        return "http_server_failure"
    if any(marker in tokens for marker in ("http_4", "http 4", "protocol_failure")):
        return "http_client_failure"
    if any(marker in tokens for marker in ("network", "connection", "request_error")):
        return "network_failure"
    if "source_unreachable" in tokens or "source_stale" in tokens:
        return "source_unreachable"
    return "incomplete_other" if status == "incomplete" else "scan_failure_other"


def classify_stage_failure(exc: BaseException) -> str:
    """Classify an exception without inspecting or publishing its message."""

    name = type(exc).__name__.casefold()
    diagnostics = getattr(exc, "diagnostics", None)
    classification = (
        str(diagnostics.get("classification") or "").casefold()
        if isinstance(diagnostics, Mapping)
        else ""
    )
    if "configuration" in name:
        return "configuration_error"
    if "timeout" in name or classification == "timeout":
        return "timeout"
    if classification == "network" or "connection" in name:
        return "connection_failure"
    if classification == "server":
        return "http_server_failure"
    if classification == "permanent":
        return "http_client_failure"
    if "authentication" in name or "permission" in name:
        return "authentication_failure"
    if "accesserror" in name:
        return "integration_access_failure"
    if "json" in name or "decode" in name:
        return "invalid_response"
    if isinstance(exc, (AssertionError, RuntimeError, ValueError, TypeError)):
        return "internal_failure"
    return "unknown_failure"


class PublicCIReporter:
    """Emit validated public events to a private, wrapper-owned side channel."""

    def __init__(self, path: Path | None):
        self.path = path
        self.receipts = None
        self._lock = threading.Lock()
        self._reported_sources: set[tuple[str, str]] = set()

    @classmethod
    def from_environment(cls) -> "PublicCIReporter":
        raw_path = os.environ.get(PUBLIC_REPORT_PATH_VARIABLE)
        return cls(Path(raw_path) if raw_path else None)

    @property
    def enabled(self) -> bool:
        return self.path is not None or self.receipts is not None

    def emit(self, event_type: str, **fields: Any) -> bool:
        if self.path is None and self.receipts is None:
            return False
        event = validate_public_event({"v": REPORT_VERSION, "type": event_type, **fields})
        if event is None:
            return False
        if self.receipts is not None:
            try:
                self.receipts.public(event)
            except Exception:
                # A receipt gap must not suppress the existing report.
                pass
        if self.path is None:
            return False
        payload = (json.dumps(event, ensure_ascii=False, separators=(",", ":")) + "\n").encode("utf-8")
        if len(payload) > MAX_EVENT_BYTES:
            return False
        try:
            with self._lock:
                descriptor = os.open(self.path, os.O_WRONLY | os.O_APPEND)
                with os.fdopen(descriptor, "ab") as report_file:
                    report_file.write(payload)
                    report_file.flush()
            return True
        except OSError:
            # Reporting is observational and must never mask the operational
            # result or change lifecycle/persistence behavior.
            return False

    def run_start(self, configured_companies: int) -> None:
        self.emit("run_start", configured_companies=int(configured_companies))

    @contextmanager
    def stage(self, stage: str) -> Iterator[None]:
        started = time.monotonic()
        self.emit(
            "stage",
            stage=stage,
            status="started",
            failure_category=None,
            duration_seconds=None,
        )
        try:
            yield
        except BaseException as exc:
            self.emit(
                "stage",
                stage=stage,
                status="failed",
                failure_category=classify_stage_failure(exc),
                duration_seconds=time.monotonic() - started,
            )
            raise
        else:
            self.emit(
                "stage",
                stage=stage,
                status="succeeded",
                failure_category=None,
                duration_seconds=time.monotonic() - started,
            )

    def skipped_stage(self, stage: str) -> None:
        self.emit(
            "stage",
            stage=stage,
            status="skipped",
            failure_category=None,
            duration_seconds=0.0,
        )

    def company_result(self, result: Any) -> None:
        name = str(getattr(getattr(result, "target", None), "name", "") or "")
        scope = str(getattr(getattr(result, "target", None), "source_scope", "") or "")
        key = (name.casefold(), scope.casefold())
        with self._lock:
            if key in self._reported_sources:
                return
            self._reported_sources.add(key)
        status = str(getattr(result, "scan_health", "failed") or "failed").casefold()
        if status not in SCAN_STATUSES:
            status = "failed"
        self.emit(
            "company",
            name=name,
            status=status,
            jobs_fetched=max(
                0,
                int(
                    getattr(result, "fetched_count", 0)
                    or getattr(result, "jobs_collected", 0)
                    or 0
                ),
            ),
            jobs_retained=max(0, int(getattr(result, "matched_count", 0) or 0)),
            reason=classify_scan_reason(result),
        )
        evidence = getattr(result, "failure_diagnostic", None)
        if status != "complete" and evidence is not None:
            self.emit("source_failure", name=name, evidence=evidence)
        if getattr(getattr(result, "target", None), "platform", None) == "eightfold":
            evidence = getattr(result, "eightfold_terminal", None)
            if evidence is None and result.stop_reason != "cooldown_active":
                return
            replacement = evidence.get("replacement") if evidence else None
            self.emit(
                "eightfold_terminal",
                name=name,
                initial=evidence.get("initial") if evidence else None,
                replacement=replacement,
                restarted=replacement is not None if evidence else None,
                enumeration_complete=evidence.get("enumeration_complete") if evidence else None,
                inventory_items=len(result.inventory_items) if evidence else None,
                jobs_collected=result.jobs_collected if evidence else None,
                jobs_retained=result.matched_count,
                stop_reason=result.stop_reason,
                coverage=status,
                absence_authority=result.authoritative_for_absence,
            )


def read_public_event_line(line: bytes) -> dict[str, Any] | None:
    """Decode and validate one bounded JSON-lines record."""

    if not line or len(line) > MAX_EVENT_BYTES or not line.endswith(b"\n"):
        return None
    try:
        value = json.loads(line.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        return None
    return validate_public_event(value)
