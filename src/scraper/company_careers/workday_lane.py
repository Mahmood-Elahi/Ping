"""Run the optional Workday lane in a process with an absolute deadline."""

from collections import deque
from dataclasses import dataclass, replace
from multiprocessing import get_context
from pickle import PickleError
from threading import Timer
import time

from src.scraper.company_careers.incremental import ResultAuthority
from src.scraper.company_careers.models import CompanyScanResult, CoverageStatus
from src.scraper.company_careers.workday_admission import (
    MAX_LANE_SECONDS,
    WorkdayAdmission,
    WorkdayAdmissionProfile,
    WorkdayLaneStopped,
    deferred_result,
)
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry


class _LaneTelemetry(WorkdayTelemetry):
    def __init__(self, send, admission):
        super().__init__(self._observe, lambda *facts: send(("receipt", facts)))
        self.send = send
        self.admission = admission

    def start(self, source, host, clock):
        started_at, receipt = super().start(source, host, clock)
        self.send(("post_started", (started_at, receipt)))
        return started_at, receipt

    def _observe(self, kind, **fields):
        if kind == "workday_queue":
            return
        if kind == "workday_post":
            self.admission.observe_post(fields["status"], fields["host_id"], fields["latency_seconds"])
            if fields["status"] == 429 and fields["cooldown_until"] is None:
                fields["cooldown_until"] = self.admission.source_retry_at
        self.send(("telemetry", (kind, fields)))


def _run_isolated_lane(pipe, deadline, *, candidates, profile, states, as_of, timeout, mappings, scan_options):
    from src.scraper.company_careers.scanner import CompanyCareersScanner

    admission = WorkdayAdmission(profile, deadline=deadline)
    admission.seed_host_deadlines(candidates, states, as_of)
    candidates = admission.reserve_recovery_capacity(candidates, states, as_of)
    admission.report_hold = lambda index, status, until: pipe.send(("provider_hold", (index, status, until)))
    telemetry = _LaneTelemetry(pipe.send, admission)
    telemetry.queue(staged=[(item.index, item.target) for item in candidates], shared=[], deferred=[], recovery_limit=0)
    scanner = CompanyCareersScanner(
        targets=[], max_workers=1, session_factory=admission.session,
        cooldown_states=states, as_of=as_of, timeout=timeout,
        parent_source_mappings=mappings, workday_telemetry=telemetry,
    )
    remaining = deque(candidates)
    deferred_warm = []
    with pipe:
        for position, item in enumerate(candidates, 1):
            state = states.get(item.source_key, {})
            telemetry.receipt("plan", item.index + 1, item.tier, position, state.get("cooldown_until"))
        while remaining:
            candidate = remaining.popleft()
            posts_before = admission.posts
            try:
                admission.start_source(candidate, states, as_of)
                result = scanner._scan_target(candidate.target, **scan_options)
                admission.check_clock()
            except WorkdayLaneStopped as stopped:
                if stopped.reason == "workday_lane_deadline":
                    return
                if (
                    candidate.tier == "warm" and admission.reserved_source is not None
                    and admission.posts == posts_before
                    and stopped.reason in {
                        "workday_lane_recovery_reserve",
                        "workday_lane_board_post_estimate",
                        "workday_lane_board_time_estimate",
                    }
                ):
                    deferred_warm.append(candidate)
                    continue
                deadline_on_host = admission.known_host_deadline(candidate.host)
                result = deferred_result(
                    candidate, stopped.reason,
                    cooldown_until=deadline_on_host.isoformat() if deadline_on_host else None,
                )
            if admission.source_retry_at and not result.provider_retry_at and not result.authoritative_for_absence:
                result = replace(
                    result, provider_retry_at=admission.source_retry_at,
                    error_type="transient_upstream_http", source_health_code="temporary_unexpected_response",
                )
            pipe.send(("result", (candidate.index, result)))
            if candidate.source_key == admission.reserved_source:
                admission.release_recovery_reserve()
                remaining.extendleft(reversed(deferred_warm))
                deferred_warm.clear()


def _deadline_messages(target, *, seconds=None, kwargs, deadline=None, request_seconds=None,
                       max_dispatches=None, report_status=False):
    """Receive complete messages until exit, including when DNS/response I/O hangs."""
    context = get_context("spawn")
    reader, writer = context.Pipe(duplex=request_seconds is not None)
    if deadline is None:
        deadline = time.monotonic() + seconds
    process = context.Process(target=target, args=(writer, deadline), kwargs=kwargs, daemon=True)
    timer = request_timer = None
    ready = False
    grants = 0
    stop = None

    def expire(reason):
        nonlocal stop
        if stop is None:
            stop = reason
        process.kill()

    with reader, writer:
        try:
            if time.monotonic() >= deadline:
                if report_status:
                    yield "supervision", (grants, "expired_resumption_window")
                return
            try:
                process.start()
            except (TypeError, AttributeError, PickleError):
                if not report_status:
                    raise
                yield "supervision", (grants, "serialization_failure")
                return
            except (RuntimeError, OSError):
                if not report_status:
                    raise
                yield "supervision", (grants, "spawn_failure")
                return
            writer.close()
            timer = Timer(max(0.0, deadline - time.monotonic()), expire, ("phase_deadline",))
            timer.daemon = True
            timer.start()
            while True:
                message = reader.recv()
                if request_seconds is not None and message[0] == "ready":
                    ready = True
                if request_seconds is not None and message[0] == "dispatch":
                    if not ready or request_timer is not None:
                        stop = "worker_protocol_failure"
                        break
                    if time.monotonic() >= deadline:
                        stop = "phase_deadline"
                        break
                    if max_dispatches is not None and grants >= max_dispatches:
                        stop = "request_budget_exhausted"
                        break
                    expires = min(deadline, time.monotonic() + request_seconds)
                    reason = "request_watchdog" if expires < deadline else "phase_deadline"
                    request_timer = Timer(max(0.0, expires - time.monotonic()), expire, (reason,))
                    request_timer.daemon = True
                    request_timer.start()
                    # Charge the grant even if writing to the child fails.
                    grants += 1
                    reader.send(expires)
                elif request_seconds is not None and message[0] == "request_finished":
                    if request_timer is None:
                        stop = "worker_protocol_failure"
                        break
                    request_timer.cancel()
                    request_timer.join()
                    request_timer = None
                yield message
        except (EOFError, OSError):
            pass
        finally:
            for watchdog in (request_timer, timer):
                if watchdog is not None:
                    watchdog.cancel()
                    watchdog.join()
            if process.pid is not None:
                if process.is_alive():
                    process.kill()
                process.join()
    if report_status:
        yield "supervision", (grants, stop)


@dataclass(frozen=True)
class WorkdayLane:
    profile: WorkdayAdmissionProfile
    dashboard_deadline: float | None = None

    def scan(self, candidates, states, as_of, timeout, mappings, scan_options, telemetry):
        received = set()
        pending = None
        provider_deadlines = {}
        started = time.monotonic()
        seconds = MAX_LANE_SECONDS
        if self.dashboard_deadline is not None:
            seconds = max(0, min(seconds, self.dashboard_deadline - started))
        if seconds <= 0:
            for candidate in candidates:
                yield candidate.index, deferred_result(candidate, "workday_lane_deadline")
            return
        try:
            for kind, payload in _deadline_messages(
                _run_isolated_lane, seconds=seconds,
                kwargs={"candidates": candidates, "profile": self.profile, "states": states, "as_of": as_of,
                        "timeout": timeout, "mappings": mappings, "scan_options": scan_options},
            ):
                if kind == "result":
                    index, result = payload
                    received.add(index)
                    yield index, result
                elif kind == "receipt":
                    if telemetry is not None:
                        telemetry.receipt(*payload)
                elif kind == "post_started":
                    pending = payload
                elif kind == "provider_hold":
                    index, status, until = payload
                    provider_deadlines[index] = status, until
                elif kind == "telemetry":
                    event, fields = payload
                    if event == "workday_post":
                        pending = None
                        if fields["status"] == 429 and fields["cooldown_until"] is not None:
                            provider_deadlines[fields["source"] - 1] = 429, fields["cooldown_until"]
                    if telemetry is not None:
                        telemetry.emit(event, **fields)
        except (TypeError, AttributeError, RuntimeError, OSError):
            # A failed start or worker transport grants no source authority.
            pass
        if pending is not None and telemetry is not None:
            when, fields = pending
            status, until = provider_deadlines.get(fields["source"] - 1, (None, None))
            telemetry.emit(
                "workday_post", **fields, status=status, latency_seconds=max(0.0, time.monotonic() - when),
                retry_after="missing", retry_after_seconds=None, cooldown_until=until if status == 429 else None,
            )
        reason = (
            "workday_lane_deadline" if time.monotonic() >= started + seconds
            else "workday_lane_worker_exit"
        )
        for candidate in candidates:
            if candidate.index in received:
                continue
            if candidate.index in provider_deadlines:
                status, until = provider_deadlines[candidate.index]
                failure = "rate_limited" if status == 429 else "transient_upstream_http"
                yield candidate.index, CompanyScanResult(
                    target=candidate.target, status=CoverageStatus.FAILED_TECHNICAL,
                    scan_state="failed", scan_completeness_reason=failure, stop_reason=failure,
                    source_health_code="temporary_unexpected_response", result_authority=ResultAuthority.INCOMPLETE,
                    error_type=failure, provider_retry_at=until,
                )
            else:
                yield candidate.index, deferred_result(candidate, reason)
