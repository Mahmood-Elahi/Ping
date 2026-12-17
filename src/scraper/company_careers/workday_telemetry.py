"""Observations from the existing Workday queue and listing transport."""

from datetime import datetime, timedelta
from hashlib import sha256
from math import isfinite
from threading import Lock

from src.scraper.company_careers.acquisition_reporting import AcquisitionObservations
from src.scraper.company_careers.models import CoverageStatus
from src.scraper.company_careers.source_cooldown import _parse_timestamp, source_health_key


class WorkdayTelemetry:
    def __init__(self, emit, receipt=None):
        self._receipt = receipt
        self._emit = emit
        self._sources = {}
        self._acquisition = None
        self._lock = Lock()

    def receipt(self, kind, source, *facts):
        if self._receipt is not None:
            try:
                self._receipt(kind, source, *facts)
            except Exception:
                # Independent from legacy summaries and provider behavior.
                pass

    def terminal_receipt(self, result, index):
        source = index + 1 if index is not None else self._sources.get(id(result.target))
        self.receipt("terminal", source, result)

    def start_acquisition(self, targets, overflow, *, adaptive, identity_blocked=None,
                          recovery_admitted=()):
        self._acquisition = None
        try:
            self._acquisition = AcquisitionObservations(
                targets, overflow, adaptive=adaptive, identity_blocked=identity_blocked,
                recovery_admitted=recovery_admitted,
            )
        except Exception:
            pass

    @property
    def acquisition_enabled(self):
        return self._acquisition is not None

    def observe_acquisition(self, method, *args):
        acquisition = self._acquisition
        if method == "enumeration_result" and acquisition is None and self._receipt is not None:
            # The isolated lane has no local aggregate collector.
            from src.scraper.company_careers.acquisition_reporting import enumeration_completed
            try:
                self.receipt("enumerated", self.source(args[0]), enumeration_completed(*args[1:]))
            except Exception:
                pass
        if acquisition is not None:
            try:
                getattr(acquisition, method)(*args)
                if method == "enumeration_result":
                    index = acquisition.index[id(args[0])]
                    self.receipt("enumerated", index + 1, acquisition.enumeration[index])
            except Exception:
                # A broken collector must never turn missing evidence into zero.
                self._acquisition = None

    def acquisition_summary(self, *, finished):
        if self._acquisition is not None:
            return self._acquisition.summary(finished=finished)
        return None

    def emit(self, event_type, **fields):
        try:
            self._emit(event_type, **fields)
        except Exception:
            # Telemetry must never affect an admission or a source result.
            pass

    def queue(self, *, staged, shared, deferred, recovery_limit, identity_blocked=()):
        self._sources = {id(target): index + 1 for index, target in (*shared, *staged)}
        self._sequence = 0
        self._first_start = None
        self._last_start = None
        self._last_host_start = {}
        for queue, entries, first_position in (
            ("staged", staged, 1),
            ("shared", shared, 1),
            ("recovery_overflow", deferred, recovery_limit + 1),
        ):
            targets = [(index, target) for index, target in entries if target.platform == "workday"]
            for position, (index, target) in enumerate(targets, first_position):
                source = index + 1
                self._sources[id(target)] = source
                self.emit("workday_queue", source=source, name=target.name, queue=queue, position=position)
        for index, target in identity_blocked:
            source = index + 1
            self._sources[id(target)] = source
            self.emit("workday_identity_exclusion", source=source, name=target.name)

    def source(self, target):
        return self._sources.get(id(target))

    def result(self, result, cooldown_states):
        source = self.source(result.target)
        if source is None:
            return
        outcome = result.scan_health
        reason = None
        cooldown_until = None
        if result.status == CoverageStatus.COOLDOWN_SKIPPED and (
            result.stop_reason.startswith("workday_lane_")
            or result.stop_reason in (
                "cooldown_active", "workday_recovery_deferred", "workday_recovery_identity_unavailable",
            )
        ):
            outcome = "skipped"
            reason = result.stop_reason
            if reason == "cooldown_active":
                state = cooldown_states.get(source_health_key(result.target), {})
                value = _parse_timestamp(state.get("cooldown_until"))
                cooldown_until = value.isoformat() if value is not None else None
            elif reason == "workday_lane_host_cooldown":
                cooldown_until = result.provider_retry_at
        self.emit("workday_result", source=source, outcome=outcome, reason=reason,
                  cooldown_until=cooldown_until)

    @staticmethod
    def host_id(host):
        return sha256(host.encode("ascii")).hexdigest()[:16]

    def start(self, source, host, clock):
        with self._lock:
            now = clock()
            if self._first_start is None:
                self._first_start = now
            previous_host = self._last_host_start.get(host)
            self._sequence += 1
            request = {
                "source": source,
                "host_id": self.host_id(host),
                "sequence": self._sequence,
                "start_seconds": now - self._first_start,
                "gap_seconds": None if self._last_start is None else now - self._last_start,
                "host_gap_seconds": None if previous_host is None else now - previous_host,
            }
            self._last_start = self._last_host_start[host] = now
        return now, request

    def finish(self, request, *, elapsed, status, retry_after_present, delay, retry_at):
        if delay is None:
            retry_after = "invalid" if retry_after_present else "missing"
        else:
            retry_after = "parsed" if isfinite(delay) else "out_of_range"
        self.emit(
            "workday_post", **request, latency_seconds=elapsed, status=status,
            retry_after=retry_after, retry_after_seconds=delay if retry_after == "parsed" else None,
            cooldown_until=retry_at,
        )


def authoritative_coverage(targets, results, source_health, *, as_of: datetime):
    """Count configured source keys observed in the 24h ending at the scan reference time."""
    cutoff = as_of - timedelta(hours=24)
    configured = {source_health_key(target): target.platform for target in targets}
    current = {
        source_health_key(result.target) for result in results if result.authoritative_for_absence
    } & configured.keys()
    rolling = set(current)
    for key in configured:
        state = source_health.get(key, {})
        previous = _parse_timestamp(state.get("last_successful_authoritative_inventory"))
        if previous is not None and cutoff < previous <= as_of:
            rolling.add(key)
    workday = {key for key, platform in configured.items() if platform == "workday"}
    return {
        "configured_sources": len(targets),
        "authoritative_sources": len(current),
        "rolling_authoritative_sources": len(rolling),
        "configured_workday": len(workday),
        "authoritative_workday": len(current & workday),
        "rolling_authoritative_workday": len(rolling & workday),
    }
