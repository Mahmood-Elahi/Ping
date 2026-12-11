"""Dependency-light allowlist for public source failure receipts."""

from typing import Any


DIAGNOSTIC_ADAPTERS = frozenset({
    "adp", "browser_rendered_html", "peoplesoft", "phenom", "sap_successfactors",
    "static_html", "workday",
})
ACQUISITION_STAGES = frozenset({
    "identity", "listing", "detail", "navigation", "pagination", "normalization",
    "reconciliation", "admission", "unknown",
})
EXCEPTION_KINDS = frozenset({
    "adapter_error", "http_error", "timeout", "connection_error",
    "request_error", "unexpected_error", "none",
})
BODY_SHAPES = frozenset({"empty", "object", "array", "markup", "scalar"})
MEDIA_KINDS = frozenset({"json", "html", "xml", "text", "other"})
HTTP_METHODS = frozenset({"GET", "POST", "HEAD"})
POSITION_KINDS = frozenset({"offset", "page"})
MAX_DIAGNOSTIC_COUNT = 20_000_000

# These paths describe provider schemas. Unrecognized response keys and all
# scalar values are excluded even when they look harmless.
RESPONSE_FIELDS = (
    "total", "totalJobs", "totalHits", "jobPostings", "jobs", "jobRequisitions",
    "data", "results", "items", "facets", "hasMore", "nextPage", "error", "errors",
)
DETAIL_MESSAGES = {
    "missing_location": "Required posting location was missing or invalid",
    "missing_apply": "Job-specific application relationship was unavailable",
    "missing_identity": "Required source or stable posting identity was unavailable",
    "collection_mutation": "Inventory changed during traversal",
    "repeated_window": "A pagination window or stable posting ID repeated",
    "inventory_mismatch": "Reported inventory did not reconcile with accepted records",
    "invalid_response": "Response did not match the reviewed parser contract",
    "missing_terminal": "Terminal inventory evidence was unavailable",
    "safety_limit": "An acquisition or inventory bound was reached",
    "http_failure": "The provider returned an HTTP failure",
    "transport_failure": "The acquisition did not receive a usable HTTP response",
    "admission": "An existing hold or budget prevented acquisition",
    "other": "The acquisition failed without a more specific safe detail",
}
_MUTATION_COUNTS = (
    "first_changed_offset", "pages_completed", "initial_total", "minimum_total",
    "maximum_total", "last_total", "overlapping_ids",
)
_INVENTORY_COUNTS = (
    "pages_requested", "pages_completed", "total_available", "jobs_collected",
    "inventory_items_collected", "hydrated_items", "unreadable_items",
    "rejected_items", "rejected_record_count",
)


def count(value: Any) -> int | None:
    return value if type(value) is int and 0 <= value <= MAX_DIAGNOSTIC_COUNT else None


def http_status(value: Any) -> int | None:
    return value if type(value) is int and 100 <= value <= 599 else None


def _enum(value: Any, allowed) -> bool:
    return isinstance(value, str) and value in allowed


def _nullable_count(value: Any) -> bool:
    return value is None or count(value) is not None


def _valid_fields(values: Any, allowed) -> bool:
    return (isinstance(values, list) and len(values) <= len(allowed)
            and all(_enum(value, allowed) for value in values) and len(values) == len(set(values)))


def valid_failure(value: Any) -> bool:
    """Independently validate every field at the public CI boundary."""
    if not isinstance(value, dict) or value.keys() != {
        "adapter", "stage", "exception", "detail", "http", "inventory", "rejections",
        "mutation", "replacement_mutation", "restart_count",
    }:
        return False
    if not all(_enum(value[key], allowed) for key, allowed in (
        ("adapter", DIAGNOSTIC_ADAPTERS), ("stage", ACQUISITION_STAGES),
        ("exception", EXCEPTION_KINDS), ("detail", DETAIL_MESSAGES),
    )):
        return False
    inventory = value["inventory"]
    if not (
        isinstance(inventory, dict) and inventory.keys() == set(_INVENTORY_COUNTS)
        and all(_nullable_count(item) for item in inventory.values())
        and _valid_fields(value["rejections"], DETAIL_MESSAGES)
        and count(value["restart_count"]) is not None
    ):
        return False
    return _valid_mutation(value["mutation"]) and _valid_mutation(value["replacement_mutation"]) and _valid_http(value["http"])


def _valid_mutation(mutation: Any) -> bool:
    return (
        mutation is None or (
            isinstance(mutation, dict) and mutation.keys() == set(_MUTATION_COUNTS) | {"total_changed"}
            and type(mutation["total_changed"]) is bool
            and all(_nullable_count(mutation[key]) for key in _MUTATION_COUNTS)
        )
    )


def _valid_http(http: Any) -> bool:
    if http is None:
        return True
    if not (
        isinstance(http, dict) and http.keys() == {"stage", "method", "status", "position", "structure"}
        and _enum(http["stage"], ACQUISITION_STAGES)
        and (http["method"] is None or _enum(http["method"], HTTP_METHODS))
        and (http["status"] is None or http_status(http["status"]) is not None)
    ):
        return False
    position, structure = http["position"], http["structure"]
    if position is not None and not (
        isinstance(position, dict) and position.keys() == {"kind", "value"}
        and _enum(position["kind"], POSITION_KINDS) and count(position["value"]) is not None
    ):
        return False
    return structure is None or (
        isinstance(structure, dict) and structure.keys() == {"media", "body_shape", "declared_bytes", "fields"}
        and (structure["media"] is None or _enum(structure["media"], MEDIA_KINDS))
        and (structure["body_shape"] is None or _enum(structure["body_shape"], BODY_SHAPES))
        and _nullable_count(structure["declared_bytes"]) and _valid_fields(structure["fields"], RESPONSE_FIELDS)
    )
