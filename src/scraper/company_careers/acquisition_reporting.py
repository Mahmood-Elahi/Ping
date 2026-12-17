"""Read-only observations for the scheduled scan's versioned acquisition report."""

from collections import Counter
from threading import Lock

from requests import exceptions as request_errors

from src.scraper.company_careers.models import CoverageStatus
from src.scraper.company_careers.source_health import (
    _independent_terminal_evidence,
    _normalize_legacy_terminal_evidence,
    _reconcile_provisional_terminal,
    _terminal_accounted_count,
    _valid_total,
)

from src.acquisition_report_schema import (
    ACQUISITION_IDENTITY_VERSION,
    ACQUISITION_VERSION,
    DEFERRAL_DISPOSITIONS,
    DISPOSITIONS,
    POST_COUNTS,
)

TRANSPORT_ERRORS = (
    request_errors.Timeout, request_errors.ConnectionError, request_errors.ChunkedEncodingError,
    request_errors.ContentDecodingError,
)
OBSERVED_DEFERRALS = (*DEFERRAL_DISPOSITIONS, "identity_unavailable")


def enumeration_completed(metadata, inventory_count):
    """Observe terminal traversal on a copy, independently of source authority."""
    evidence = dict(metadata)
    _normalize_legacy_terminal_evidence(evidence, inventory_count)
    _reconcile_provisional_terminal(evidence, inventory_count)
    if any(evidence.get(key) is True for key in (
        "has_more", "next_url_present", "next_cursor_present",
        "collection_changed_during_scan", "total_count_changed", "pagination_evidence_malformed",
        "pagination_evidence_conflicting", "safety_limit_reached", "repeated_stable_ids",
        "duplicate_ids", "repeated_page", "html_truncated", "response_truncated",
    )) or evidence.get("terminal_page_fully_processed") is False or evidence.get("next_page") is not None:
        return False
    total = evidence.get("total_available")
    if evidence.get("authoritative_total_present") and (
        not _valid_total(total) or total != _terminal_accounted_count(evidence, inventory_count)
    ):
        return False
    if _independent_terminal_evidence(evidence, inventory_count):
        return True
    # A legacy result with no terminal or explicit partial observation cannot
    # establish what its adapter traversed.
    return None


class AcquisitionObservations:
    def __init__(self, targets, overflow, *, adaptive, identity_blocked=None, recovery_admitted=()):
        self.index = {id(target): i for i, target in enumerate(targets)}
        self.configured = set(range(len(targets)))
        if len(self.index) != len(self.configured):
            raise ValueError("Report correlation requires a target object per source slot")
        self.workday = {i for i, target in enumerate(targets) if target.platform == "workday"}
        self.identity_blocked = None if identity_blocked is None else {i for i, _ in identity_blocked}
        self.recovery_admitted = {i for i, _ in recovery_admitted}
        self.recovery_overflow = {i for i, _ in overflow}
        self.selected = self.configured - self.recovery_overflow - (self.identity_blocked or set())
        self.adaptive = self.workday if adaptive else set()
        self._lock = Lock()
        self.invoked = set()
        self.enumeration = {}
        self.results = {}
        self.response_exceptions = set()
        self.dispositions = {i: set() for i in self.configured}
        self.metered = set()
        self.posts = Counter()
        self.metered_unavailable = set()

    def invocation(self, target, metered):
        i = self.index[id(target)]
        with self._lock:
            self.invoked.add(i)
            if i in self.workday and not metered:
                self.metered_unavailable.add(i)

    def enumeration_result(self, target, metadata, inventory_count):
        i = self.index[id(target)]
        observed = enumeration_completed(metadata, inventory_count)
        with self._lock:
            self.enumeration[i] = observed

    def failure(self, target, exc):
        i = self.index[id(target)]
        with self._lock:
            classes = self.dispositions[i]
            if isinstance(exc, request_errors.HTTPError) and exc.response is not None:
                self.response_exceptions.add(i)
                classes.add("http_response")
                if 400 <= exc.response.status_code <= 599:
                    classes.add("provider_failure")
            if isinstance(exc, TRANSPORT_ERRORS):
                classes.add("transport_failure")

    def post(self, target, status, transport_failed, evidence_available):
        i = self.index[id(target)]
        with self._lock:
            classes = self.dispositions[i]
            self.metered.add(i)
            self.posts["requests"] += 1
            if not evidence_available:
                self.metered_unavailable.add(i)
            if status is not None:
                classes.add("http_response")
                self.posts["http_responses"] += 1
                self.posts["http_429"] += status == 429
                if 400 <= status <= 599:
                    classes.add("provider_failure")
                    self.posts["provider_failures"] += 1
            if transport_failed:
                classes.add("transport_failure")
                self.posts["transport_failures"] += 1
            if status is None and not transport_failed:
                self.posts["unresolved"] += 1
                classes.add("unknown_failure_stage")

    def request_deferral(self, target, reason):
        i = self.index[id(target)]
        with self._lock:
            self.dispositions[i].add(
                "request_admission_backpressure" if reason == "cross_host_pause" else "provider_hold"
            )

    def terminal(self, result, index):
        i = self.index[id(result.target)] if index is None else index
        with self._lock:
            self.results[i] = result
            classes = self.dispositions[i]
            if result.status == CoverageStatus.COOLDOWN_SKIPPED:
                if result.stop_reason == "workday_recovery_deferred":
                    classes.add("recovery_overflow")
                elif result.stop_reason == "workday_recovery_identity_unavailable":
                    classes.add("identity_unavailable")
                elif result.stop_reason == "cooldown_active":
                    classes.add("stored_cooldown")
                elif result.error_type == "rate_limit_wait" or result.stop_reason == "workday_lane_host_cooldown":
                    classes.add("provider_hold")
                elif result.error_type == "rate_limit_backpressure":
                    classes.add("request_admission_backpressure")
                else:
                    classes.add("other_internal_deferral")
            if result.transport_failure == "request_timeout":
                classes.add("transport_failure")
            if (
                result.status == CoverageStatus.FAILED_TECHNICAL
                and i not in self.response_exceptions
                and not {"provider_failure", "transport_failure"} & classes
            ):
                classes.add("unknown_failure_stage")

    def _source_counts(self, scope):
        represented = scope & self.results.keys()
        dispositions = Counter(tag for i in scope for tag in self.dispositions[i])
        unavailable = bool(scope & self.adaptive)
        enumeration_unknown = sum(self.enumeration.get(i) is None for i in scope & self.invoked)
        enumeration_confirmed = sum(self.enumeration.get(i) is True for i in scope)
        return {
            "configured": len(scope),
            "represented": len(represented),
            "selected": None if unavailable else len(scope & self.selected),
            "adapter_invoked": None if unavailable else len(scope & self.invoked),
            "enumeration_completed": None if unavailable or enumeration_unknown else enumeration_confirmed,
            "enumeration_confirmed": None if unavailable else enumeration_confirmed,
            "enumeration_unavailable": None if unavailable else enumeration_unknown,
            "authoritative_complete": sum(self.results[i].authoritative_for_absence for i in represented),
            "internally_deferred": sum(
                bool(self.dispositions[i].intersection(OBSERVED_DEFERRALS)) for i in scope
            ),
            **{
                tag: None if unavailable and tag in {
                    "http_response", "provider_failure", "transport_failure", "unknown_failure_stage",
                    "request_admission_backpressure",
                } else dispositions[tag]
                for tag in DISPOSITIONS
            },
        }

    def summary(self, *, finished):
        with self._lock:
            posts = None
            if self.workday and not (self.adaptive or self.metered_unavailable):
                posts = {**{name: self.posts[name] for name in POST_COUNTS}, "sources": len(self.metered)}
            summary = {
                "acquisition_version": ACQUISITION_VERSION,
                "scan_finished": finished,
                "all_sources": self._source_counts(self.configured),
                "workday": self._source_counts(self.workday),
                "workday_listing_posts": posts,
            }
            if self.identity_blocked is not None:
                summary["acquisition_version"] = ACQUISITION_IDENTITY_VERSION
                summary["workday_recovery"] = {
                    "identity_unavailable": len(self.identity_blocked),
                    "identity_eligible": len(self.recovery_admitted) + len(self.recovery_overflow),
                    "admitted": len(self.recovery_admitted),
                    "overflow": len(self.recovery_overflow),
                    "admitted_contacted": (
                        None if posts is None else len(self.recovery_admitted & self.metered)
                    ),
                }
            return summary
