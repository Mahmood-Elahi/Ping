"""Single, reviewed Workday continuation of the legacy serial recovery lane."""

from dataclasses import dataclass, replace
from datetime import datetime, timezone
import json
from pickle import PickleError
import time
from urllib.parse import urlsplit

import requests

from src.scraper.company_careers.acquisition_reporting import enumeration_completed
from src.scraper.company_careers.adapters import workday
from src.scraper.company_careers.models import CompanyScanResult, CoverageStatus
from src.scraper.company_careers.source_cooldown import _parse_timestamp, cooldown_active, source_health_key
from src.scraper.company_careers.workday_admission import has_authoritative_workday_binding
from src.scraper.company_careers.workday_lane import _deadline_messages
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry
from src.scraper.company_careers.workday_throttle import (
    CORRELATED_SPACING, HOST, LISTING, SPACING, WINDOW,
    WorkdayListingSession, WorkdayRateLimit, WorkdayRedirect,
    WorkdayThrottle, retry_seconds,
)

MAX_POSTS = 2
PHASE_SECONDS = 90
MIN_HEADROOM = 15
REQUEST_SECONDS = 6
TRIAL_EVENT = "workday_post_pause_trial"


def _utc_timestamp(seconds):
    try:
        return datetime.fromtimestamp(seconds, timezone.utc).isoformat()
    except (OverflowError, OSError, ValueError):
        return datetime.max.replace(tzinfo=timezone.utc).isoformat()


def _report_trial(telemetry, reason, *, evaluated=True, source=None, candidate_retained=False,
                  worker_ready=False, dispatch_grants=0, observed_posts=0, supervisor_stop=None,
                  enumeration_observed=False, authoritative_complete=False, partial_inventory=False,
                  additional_429=False, stronger_provider_restriction=False, response_hold_until=None,
                  **timing):
    if telemetry is not None:
        telemetry.emit(
            TRIAL_EVENT, evaluated=evaluated, source=source, candidate_retained=candidate_retained,
            worker_ready=worker_ready, dispatch_grants=dispatch_grants, observed_posts=observed_posts,
            supervisor_stop=supervisor_stop, enumeration_observed=enumeration_observed,
            authoritative_complete=authoritative_complete, partial_inventory=partial_inventory,
            additional_429=additional_429, stronger_provider_restriction=stronger_provider_restriction,
            response_hold_until=response_hold_until, stopping_reason=reason,
            **dict.fromkeys((
                "pause_activated_at", "pause_until", "provider_hold_until", "blocking_hold_until",
                "eligible_at", "readiness_deadline", "phase_deadline", "wait_seconds",
                "execution_headroom_seconds", "phase_elapsed_seconds",
            )) | timing,
        )


def report_not_evaluated(telemetry):
    _report_trial(telemetry, "not_evaluated", evaluated=False)


@dataclass(frozen=True)
class ReviewedBoard:
    source_key: str
    url: str
    max_posts: int

    def matches(self, target):
        return (
            1 <= self.max_posts <= MAX_POSTS
            and source_health_key(target) == self.source_key
            and has_authoritative_workday_binding(target)
            and self.url == _listing_url(target)
        )


# A release review must bind the exact fingerprint, CXS route and permitted
# POST ceiling, with provider permission for the fixed timing envelope above.
REVIEWED_BOARD: ReviewedBoard | None = None


def _listing_url(target):
    site = target.workday_identity["expected_workday_site"].casefold()
    site_id = next(site_id for site_id in workday._candidate_site_ids(target) if site_id.casefold() == site)
    return f"https://{workday._expected_workday_host(target)}/wday/cxs/{target.tenant}/{site_id}/jobs"


class ResumptionThrottle(WorkdayThrottle):
    """Collect safety facts separately from the optional request receipts."""

    def __init__(self, approval, dashboard_deadline, **timing):
        super().__init__(**timing)
        self.approval = approval
        self.dashboard_deadline = dashboard_deadline
        self.first_pause = None
        self.contacted = set()
        self.posts = 0
        self.unapplied_429 = 0
        self.restricted = False
        self.used = False

    def session(self):
        return _InitialSession(self)

    def throttled(self, host, retry_after):
        delay, retry_at = super().throttled(host, retry_after)
        self.unapplied_429 -= 1
        if self.first_pause is None and self._paused_until:
            self.first_pause = self._paused_until - WINDOW
        return delay, retry_at

    def eligible(self, target, targets, states):
        return self.approval.matches(target) and self._stored_hold(target, targets, states)[0] is None

    def _stored_hold(self, target, targets, states):
        as_of = datetime.fromtimestamp(self.wall_clock(), timezone.utc)
        state = states.get(source_health_key(target))
        if cooldown_active(state, as_of=as_of):
            return "persistent_source_cooldown", _parse_timestamp(state["cooldown_until"]).isoformat()
        host = workday._expected_workday_host(target)
        holds = (
            _parse_timestamp(state["cooldown_until"])
            for other in targets if other.platform == "workday" and workday._expected_workday_host(other) == host
            if cooldown_active(state := states.get(source_health_key(other)), as_of=as_of)
        )
        until = max(holds, default=None)
        return ("host_cooldown", until.isoformat()) if until else (None, None)

    def _timing(self, started, first_dispatch, *, blocking_hold_until=None):
        now, wall = self.clock(), self.wall_clock()

        def when(monotonic_time):
            return _utc_timestamp(wall + (monotonic_time - now))

        provider_hold = max(self._retry_at.values(), default=None)
        timing = dict(
            provider_hold_until=_utc_timestamp(provider_hold[1]) if provider_hold else None,
            blocking_hold_until=blocking_hold_until,
        )
        if self.first_pause is not None:
            ready_at, deadline = self._window()
            timing.update(
                pause_activated_at=when(self.first_pause), pause_until=when(self._paused_until),
                eligible_at=when(ready_at), readiness_deadline=when(deadline - MIN_HEADROOM),
                phase_deadline=when(deadline), execution_headroom_seconds=max(0, deadline - max(started, ready_at)),
                phase_elapsed_seconds=max(0, now - self.first_pause),
            )
        if first_dispatch is not None:
            timing["wait_seconds"] = max(0, first_dispatch - started)
        return timing

    def _window(self):
        # Both triggering hosts' deadlines govern the experiment, even for
        # a different board. Include later observed 429s and reserved pacing.
        ready_at = max(self._paused_until, self._next_start,
                       *(hold[0] for hold in self._retry_at.values()))
        return ready_at, min(self.first_pause + PHASE_SECONDS, self.dashboard_deadline)

    def report_unretained(self, results, admitted, states, telemetry):
        if telemetry is None:
            return
        index, row = next(
            ((index, row) for index, row in enumerate(results) if
             source_health_key(row.target).rsplit(":", 1)[0] == self.approval.source_key.rsplit(":", 1)[0]),
            (None, None),
        )
        hold = None
        if row is None:
            reason = "reviewed_board_absent"
        elif not self.approval.matches(row.target):
            reason = "identity_or_fingerprint_mismatch"
        elif row.stop_reason == "cooldown_active":
            reason = "persistent_source_cooldown"
            hold = _parse_timestamp(states[source_health_key(row.target)]["cooldown_until"]).isoformat()
        elif index not in admitted:
            reason = "reviewed_board_not_admitted"
        elif row.error_type == "rate_limit_wait":
            reason, hold = "host_cooldown", row.provider_retry_at
        elif self.first_pause is None:
            reason = "no_qualifying_cross_host_pause"
        elif self.approval.url in self.contacted:
            reason = "reviewed_board_already_contacted"
        elif row.error_type != "rate_limit_backpressure":
            reason = "not_deferred_solely_by_cross_host_pause"
        else:
            reason, hold = self._stored_hold(row.target, (item.target for item in results), states)
            reason = reason or "no_reviewed_candidate_retained"
        _report_trial(telemetry, reason, source=index + 1 if index is not None else None,
                      **self._timing(self.clock(), None, blocking_hold_until=hold))

    def resume(self, initial, *, targets, states, timeout, mappings, options, telemetry, source=None):
        target = initial.target
        started = self.clock()
        reason = blocking_hold = None
        if self.used:
            reason = "resumption_window_used"
        elif self.first_pause is None:
            reason = "no_qualifying_cross_host_pause"
        elif self.restricted or self.unapplied_429:
            reason = "provider_restriction"
        elif self.approval.url in self.contacted:
            reason = "reviewed_board_already_contacted"
        elif not self.approval.matches(target):
            reason = "identity_or_fingerprint_mismatch"
        else:
            reason, blocking_hold = self._stored_hold(target, targets, states)
            if reason is None:
                ready_at, deadline = self._window()
                now = self.clock()
                if now >= deadline:
                    reason = "expired_resumption_window"
                elif deadline - max(now, ready_at) < MIN_HEADROOM:
                    reason = "insufficient_execution_headroom"
        if reason is not None:
            _report_trial(telemetry, reason, source=source, candidate_retained=True,
                          **self._timing(started, None, blocking_hold_until=blocking_hold))
            return initial

        self.used = True
        outcome = initial
        pending = hold = None
        first_dispatch = supervisor_stop = worker_stop = None
        ready = additional_429 = restricted = False
        enumeration = None
        grants = observed_posts = 0
        try:
            for kind, data in _deadline_messages(
                _run_resumption, deadline=deadline, request_seconds=REQUEST_SECONDS,
                max_dispatches=self.approval.max_posts, report_status=True,
                kwargs=dict(
                    target=target, approval=self.approval, cooldown=states.get(source_health_key(target)),
                    timeout=timeout, mappings=mappings, options=options,
                    ready_at=ready_at, paced_until=self._paced_until,
                ),
            ):
                if kind == "ready":
                    ready = True
                elif kind == "dispatch":
                    grants += 1
                    if first_dispatch is None:
                        first_dispatch = self.clock()
                elif kind == "supervision":
                    grants, supervisor_stop = data
                elif kind == "worker_stop":
                    worker_stop = data
                elif kind == "post_started":
                    observed_posts += 1
                    pending = _PostObservation(target, telemetry, data)
                    if telemetry is not None:
                        telemetry.receipt("dispatch", source, "listing")
                elif kind == "headers":
                    status, hint, _, retry_at = data
                    if telemetry is not None:
                        telemetry.receipt("response", source, status)
                    additional_429 |= status == 429
                    restricted |= status != 429 and (status != 200 or hint)
                    if retry_at is not None:
                        hold = status, retry_at
                    if pending is not None:
                        pending.headers = data
                    else:
                        # Headers still independently confirm contact if the
                        # optional transport-start observation was lost.
                        observed_posts += 1
                        if telemetry is not None:
                            telemetry.receipt("dispatch", source, "listing")
                            telemetry.observe_acquisition("post", target, status, False, False)
                elif kind == "request_finished" and pending is not None:
                    pending.finish(*data)
                    pending = None
                elif kind == "enumeration_result":
                    enumeration = data
                    if telemetry is not None:
                        telemetry.observe_acquisition("enumeration_result", target, *data)
                elif kind == "result":
                    outcome = replace(data, target=target)
        except (TypeError, AttributeError, PickleError):
            supervisor_stop = "serialization_failure"
        except (RuntimeError, OSError):
            supervisor_stop = "spawn_failure" if not ready else "worker_protocol_failure"
        if pending is not None:
            pending.finish(self.clock(), True)
        if telemetry is not None and grants > observed_posts:
            # A grant without a start or response leaves metering unavailable
            # for the resumed invocation. It does not prove zero requests.
            telemetry.observe_acquisition("invocation", target, False)
        if hold is not None and outcome.provider_retry_at != hold[1]:
            status, retry_at = hold
            if status == 429:
                failure = "rate_limited"
            elif status in (408, 425, 500, 502, 503, 504):
                failure = "transient_upstream_http"
            else:
                failure = "rate_limit_wait"
            outcome = CompanyScanResult(
                target=target, status=CoverageStatus.FAILED_TECHNICAL,
                scan_state="failed", scan_completeness_reason=failure, stop_reason=failure,
                source_health_code="temporary_unexpected_response",
                error_type=failure, provider_retry_at=retry_at,
            )
        partial = outcome.scan_state == "incomplete" and outcome.fetched_count > 0
        if telemetry is not None and outcome.scan_state == "incomplete" and enumeration is not None:
            try:
                partial = partial or enumeration_completed(*enumeration) is False
            except Exception:
                pass
        if additional_429:
            reason = "additional_http_429"
        elif restricted:
            reason = "stronger_provider_restriction"
        elif outcome.authoritative_for_absence:
            reason = "authoritative_completion"
        elif outcome.stop_reason == "workday_request_budget_exhausted":
            reason = "request_budget_exhausted"
        elif partial:
            reason = "partial_inventory"
        elif supervisor_stop:
            reason = supervisor_stop
        elif not ready:
            reason = "worker_readiness_failure"
        elif worker_stop:
            reason = worker_stop
        else:
            reason = "worker_result" if outcome is not initial else "worker_result_unavailable"
        _report_trial(
            telemetry, reason, source=source, candidate_retained=True, worker_ready=ready,
            dispatch_grants=grants, observed_posts=observed_posts, supervisor_stop=supervisor_stop,
            enumeration_observed=enumeration is not None, authoritative_complete=outcome.authoritative_for_absence,
            partial_inventory=partial, additional_429=additional_429, stronger_provider_restriction=restricted,
            response_hold_until=hold[1] if hold else None,
            **self._timing(started, first_dispatch if first_dispatch is not None else self.clock()),
        )
        return outcome


class _InitialSession(WorkdayListingSession):
    def send_admitted(self, request, **kwargs):
        url = urlsplit(request.url)
        if (
            request.method == "POST" and url.scheme == "https"
            and HOST.fullmatch(url.hostname or "") and LISTING.fullmatch(url.path)
        ):
            self.throttle.contacted.add(request.url)
            self.throttle.posts += 1
            request.register_hook("response", self._observe_headers)
        return super().send_admitted(request, **kwargs)

    def _observe_headers(self, response, **_kwargs):
        status = response.status_code
        hint = response.headers.get("Retry-After")
        if status == 429:
            self.throttle.unapplied_429 += 1
            if hint is not None and retry_seconds(hint, self.throttle.wall_clock()) is None:
                self.throttle.restricted = True
        elif hint is not None or status in (401, 403, 407) or 300 <= status < 400:
            self.throttle.restricted = True


class _ResumptionSession(WorkdayListingSession):
    def __init__(self, throttle, pipe, target, approval, cooldown, deadline):
        super().__init__(throttle)
        self.pipe, self.target, self.approval = pipe, target, approval
        self.cooldown, self.deadline = cooldown, deadline
        self.posts = 0
        self.stopped = False

    def _eligible(self):
        return (
            self.approval.matches(self.target)
            and not cooldown_active(
                self.cooldown, as_of=datetime.fromtimestamp(self.throttle.wall_clock(), timezone.utc),
            )
        )

    def send(self, request, **kwargs):
        expected_body = workday._body_variants(
            self.posts * workday.PAGE_SIZE, self.target.applied_facets,
        )[0]
        if (
            self.stopped or self.posts >= self.approval.max_posts or request.method != "POST"
            or request.url != self.approval.url or json.loads(request.body or "null") != expected_body
        ):
            # Keep accepted earlier pages and mark the traversal incomplete.
            raise workday._RequestBudgetExceeded("Workday resumption route or POST limit")
        return super().send(request, **kwargs)

    def send_admitted(self, request, **kwargs):
        now = self.throttle.clock()
        if now >= self.deadline:
            raise _TrialStopped("phase_deadline")
        if not self.posts and self.deadline - now < MIN_HEADROOM:
            raise _TrialStopped("insufficient_execution_headroom")
        if not self._eligible():
            raise _TrialStopped("worker_eligibility_failure")
        # Obtain a kill deadline before entering Requests. The dispatch
        # counter is independent of response processing and optional telemetry.
        self.pipe.send(("dispatch", None))
        expires = self.pipe.recv()
        now = self.throttle.clock()
        if now >= expires or not self._eligible():
            raise _TrialStopped("worker_dispatch_expired")
        request.register_hook("response", self._observe_headers)
        self.posts += 1
        transport_failed = False
        try:
            now = self.throttle.clock()
            if now >= expires:
                raise _TrialStopped("worker_dispatch_expired")
            # Preserve spacing from the actual handoff after the watchdog
            # handshake. The throttle may already have reserved a later start.
            spacing = CORRELATED_SPACING if now < self.throttle._paced_until else SPACING
            self.throttle._next_start = max(self.throttle._next_start, now + spacing)
            kwargs["timeout"] = min(kwargs["timeout"], expires - now, REQUEST_SECONDS)
            _observe(self.pipe, "post_started", now)
            return super().send_admitted(request, **kwargs)
        except (requests.Timeout, requests.ConnectionError, requests.exceptions.ChunkedEncodingError,
                requests.exceptions.ContentDecodingError):
            transport_failed = self.stopped = True
            raise
        finally:
            now = self.throttle.clock()
            if now >= expires:
                raise _TrialStopped("request_watchdog" if expires < self.deadline else "phase_deadline")
            self.pipe.send(("request_finished", (now, transport_failed)))

    def _observe_headers(self, response, **_kwargs):
        status = response.status_code
        hint = response.headers.get("Retry-After")
        delay = retry_seconds(hint, self.throttle.wall_clock())
        retry_at = None
        if status == 429 or delay is not None:
            wait = WINDOW if delay is None else delay
            limit = WorkdayRateLimit(
                f"Workday HTTP {status} during resumption",
                retry_at=self.throttle.wall_clock() + wait, physical_response=response,
            )
            retry_at = limit.retry_at
        self.pipe.send(("headers", (status, hint is not None, delay, retry_at)))
        # Respond to access restrictions at headers, even if the body stalls.
        if status == 200 and hint is None:
            return
        self.stopped = True
        response.close()
        if status == 429:
            raise limit
        if 300 <= status < 400:
            raise WorkdayRedirect("Unreviewed Workday CXS redirect", response=response)
        raise requests.HTTPError(f"Workday HTTP {status} during resumption", response=response)


class _TrialStopped(BaseException):
    """Stop without reporting a synthetic source failure."""


def _observe(pipe, kind, data):
    try:
        pipe.send((kind, data))
    except Exception:
        # These observations are independent of dispatch and source authority.
        pass


class _EnumerationObserver(WorkdayTelemetry):
    def __init__(self, pipe):
        super().__init__(None)
        self.pipe = pipe

    def observe_acquisition(self, method, target, *args):
        if method == "enumeration_result":
            metadata, inventory_count = args
            _observe(self.pipe, method, (dict(metadata), inventory_count))


def _run_resumption(pipe, deadline, *, target, approval, cooldown, timeout, mappings, options,
                    ready_at, paced_until, timing=None):
    from src.scraper.company_careers.scanner import CompanyCareersScanner

    throttle = WorkdayThrottle(**(timing or {}))
    throttle._paced_until = paced_until
    throttle._next_start = ready_at
    session = _ResumptionSession(throttle, pipe, target, approval, cooldown, deadline)
    with pipe, session:
        if deadline - max(ready_at, throttle.clock()) < MIN_HEADROOM:
            return
        if not session._eligible():
            return
        pipe.send(("ready", None))
        try:
            result = CompanyCareersScanner(
                targets=[], session=session, timeout=min(timeout, REQUEST_SECONDS),
                parent_source_mappings=mappings, workday_telemetry=_EnumerationObserver(pipe),
            )._scan_target(target, browser_batch=None, browser_batch_error=None, **options)
        except _TrialStopped as stopped:
            _observe(pipe, "worker_stop", stopped.args[0])
            return
        if throttle.clock() < deadline:
            pipe.send(("result", result))


class _PostObservation:
    def __init__(self, target, telemetry, started):
        self.target, self.telemetry, self.started = target, telemetry, started
        self.headers = None, False, None, None
        self.receipt = None
        if telemetry is not None:
            try:
                self.receipt = telemetry.start(
                    telemetry.source(target), workday._expected_workday_host(target), lambda: started,
                )[1]
            except Exception:
                pass

    def finish(self, ended, transport_failed):
        if self.telemetry is None:
            return
        status, hint, delay, retry_at = self.headers
        try:
            self.telemetry.observe_acquisition("post", self.target, status, transport_failed, self.receipt is not None)
            if self.receipt is not None:
                self.telemetry.finish(
                    self.receipt, elapsed=max(0.0, ended - self.started), status=status,
                    retry_after_present=hint, delay=delay, retry_at=retry_at,
                )
        except Exception:
            pass
