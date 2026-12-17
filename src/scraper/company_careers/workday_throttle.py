"""Scan-local backpressure for Workday's tenant-scoped CXS listing POSTs."""
from datetime import datetime, timezone
from email.utils import parsedate_to_datetime
import re
import threading
import time
from urllib.parse import urlsplit

import requests

from src.scraper.company_careers.acquisition_reporting import TRANSPORT_ERRORS


HOST = re.compile(r"[a-z0-9-]+\.wd[0-9]+\.myworkdayjobs\.com")
LISTING = re.compile(r"/wday/cxs/[A-Za-z0-9_-]+/[A-Za-z0-9_-]+/jobs")
WINDOW = 60
SPACING = 1.0
CORRELATED_SPACING = 3.0


def retry_seconds(value, now):
    value = (value or "").strip()
    if value.isascii() and value.isdecimal():
        digits = value.lstrip("0") or "0"
        return int(digits) if len(digits) <= 12 else float("inf")
    try:
        date = parsedate_to_datetime(value)
        if date.tzinfo is None:
            date = date.replace(tzinfo=timezone.utc)
        return max(0, date.timestamp() - now)
    except (TypeError, ValueError, OverflowError):
        return None


class WorkdayRateLimit(requests.HTTPError):
    """A physical 429 or a scan-local admission held by an earlier 429."""

    def __init__(self, message, *, retry_at=None, physical_response=None, request=None,
                 hold_seconds=None):
        super().__init__(message, response=physical_response, request=request)
        self.physical = physical_response is not None
        self.reason = "rate_limit_backpressure"
        self.retry_at = None
        self.hold_seconds = hold_seconds
        if retry_at is not None:
            self.reason = "rate_limited" if self.physical else "rate_limit_wait"
            try:
                deadline = datetime.fromtimestamp(retry_at, timezone.utc)
            except (OverflowError, OSError, ValueError):
                # An out-of-range provider delay requires operator review.
                deadline = datetime.max.replace(tzinfo=timezone.utc)
            self.retry_at = deadline.isoformat()


class WorkdayRedirect(requests.HTTPError):
    """An unreviewed redirect on the identity-bound CXS POST."""


class WorkdayThrottle:
    """Share pacing decisions across source workers, never a requests.Session."""
    def __init__(self, *, clock=time.monotonic, sleep=time.sleep, wall_clock=time.time):
        self.clock, self.sleep, self.wall_clock = clock, sleep, wall_clock
        self._lock = threading.Lock()
        self._retry_at = {}
        self._signals = {}
        self._paused_until = self._paced_until = self._next_start = 0.0

    def session(self):
        return WorkdayListingSession(self)

    def hold_until(self, host, epoch):
        """Seed an exact host hold without fabricating a new 429 signal."""
        with self._lock:
            until = self.clock() + (epoch - self.wall_clock())
            if until > self._retry_at.get(host, (0, 0))[0]:
                self._retry_at[host] = until, epoch

    def observe_service_retry_after(self, host, header):
        wall_now = self.wall_clock()
        delay = retry_seconds(header, wall_now)
        if delay is None:
            return None
        epoch = wall_now + delay
        self.hold_until(host, epoch)
        return WorkdayRateLimit("Workday service hold", retry_at=epoch).retry_at

    def throttled(self, host, retry_after):
        with self._lock:
            now, wall_now = self.clock(), self.wall_clock()
            delay = retry_seconds(retry_after, wall_now)
            wait = WINDOW if delay is None else delay
            deadline, retry_at = self._retry_at.get(host, (float("-inf"), 0))
            if now + wait > deadline:
                retry_at = wall_now + wait
                self._retry_at[host] = now + wait, retry_at
            self._signals = {h: t for h, t in self._signals.items() if t > now - WINDOW}
            self._signals[host] = now
            if len(self._signals) >= 2:
                self._paused_until = now + WINDOW
                self._paced_until = self._paused_until + WINDOW
        return delay, retry_at

    def admit(self, host):
        while True:
            with self._lock:
                now = self.clock()
                deadline, retry_at = self._retry_at.get(host, (0, 0))
                if now < deadline:
                    raise WorkdayRateLimit(
                        "Workday HTTP 429 cooldown for " + host, retry_at=retry_at,
                    )
                if now < self._paused_until:
                    raise WorkdayRateLimit(
                        "Workday listing request deferred after 429s across hosts",
                        hold_seconds=self._paused_until - now,
                    )
                wait = self._next_start - now
                if wait <= 0:
                    spacing = CORRELATED_SPACING if now < self._paced_until else SPACING
                    self._next_start = now + spacing
                    return
            self.sleep(wait)


class WorkdayListingSession(requests.Session):
    def __init__(self, throttle):
        super().__init__()
        self.throttle = throttle
        self.rejection_deadline = None
        self.service_retry_at = None
        self.telemetry = None
        self.telemetry_source = None
        self.acquisition_observer = None
        self.listing_posts_dispatched = 0

    def remaining_listing_posts(self):
        return None

    @staticmethod
    def _listing_host(request):
        url = urlsplit(request.url)
        host = url.hostname or ""
        if (request.method == "POST" and url.scheme == "https" and HOST.fullmatch(host)
                and LISTING.fullmatch(url.path)):
            return host
        return None

    def send_admitted(self, request, **kwargs):
        """Dispatch one admitted request, including redirect hops re-entering send()."""
        listing = self._listing_host(request) is not None
        if listing:
            self.listing_posts_dispatched += 1
        if self.telemetry is None or self.telemetry_source is None:
            return super().send(request, **kwargs)
        channel = request.method if request.method in {"GET", "POST"} else "other"
        self.telemetry.receipt("dispatch", self.telemetry_source, "listing" if listing else channel)
        # Redirects re-enter send. Inspect the first response only, since
        # subsequent hops have already recorded their own status.
        response = super().send(request, **kwargs)
        first = response.history[0] if getattr(response, "history", None) else response
        self.telemetry.receipt("response", self.telemetry_source, first.status_code,
                               urlsplit(request.url).hostname, "Retry-After" in first.headers)
        return response

    def send(self, request, **kwargs):
        host = self._listing_host(request)
        if host is None:
            return self.send_admitted(request, **kwargs)
        if self.rejection_deadline is not None:
            limit = WorkdayRateLimit("Workday HTTP 429 on this source", retry_at=self.rejection_deadline)
            self._observe_deferral(host, "source_429", limit)
            raise limit
        try:
            self.throttle.admit(host)
        except WorkdayRateLimit as limit:
            self._observe_deferral(
                host, "host_cooldown" if limit.retry_at is not None else "cross_host_pause", limit,
            )
            raise
        kwargs["allow_redirects"] = False
        observed_response = None

        def observe_headers(response, **_kwargs):
            # Requests dispatches response hooks before consuming the body.
            # Keep the status even if the subsequent body read fails.
            nonlocal observed_response, retry_at, delay
            observed_response = response
            if response.status_code == 503:
                header = response.headers.get("Retry-After")
                delay = retry_seconds(header, self.throttle.wall_clock())
                retry_at = self.throttle.observe_service_retry_after(host, header)
                self.service_retry_at = retry_at

        request.register_hook("response", observe_headers)
        receipt = None
        if self.telemetry is not None and self.telemetry_source is not None:
            try:
                receipt = self.telemetry.start(self.telemetry_source, host, self.throttle.clock)
            except Exception:
                receipt = None
        response = None
        elapsed = None
        delay = None
        retry_at = None
        transport_failed = False
        try:
            response = self.send_admitted(request, **kwargs)
            if receipt is not None:
                elapsed = self.throttle.clock() - receipt[0]
            if 300 <= response.status_code < 400:
                response.close()
                raise WorkdayRedirect(
                    "Unreviewed Workday CXS redirect for " + host, response=response, request=request,
                )
            if response.status_code == 429:
                delay, self.rejection_deadline = self.throttle.throttled(
                    host, response.headers.get("Retry-After")
                )
                response.close()
                hint = "" if delay is None else f" (Retry-After {delay:.0f}s)"
                limit = WorkdayRateLimit(
                    "Workday HTTP 429 for " + host + hint, retry_at=self.rejection_deadline,
                    physical_response=response, request=request,
                )
                retry_at = limit.retry_at
                raise limit
            return response
        except TRANSPORT_ERRORS:
            transport_failed = True
            if observed_response is not None and observed_response.status_code == 429:
                delay, self.rejection_deadline = self.throttle.throttled(
                    host, observed_response.headers.get("Retry-After")
                )
                limit = WorkdayRateLimit(
                    "Workday HTTP 429 during body failure", retry_at=self.rejection_deadline,
                    physical_response=observed_response, request=request,
                )
                retry_at = limit.retry_at
                raise limit
            raise
        finally:
            request.deregister_hook("response", observe_headers)
            if receipt is not None:
                self._observe_post(
                    receipt, response if response is not None else observed_response, elapsed, delay, retry_at,
                )
            if self.acquisition_observer is not None:
                try:
                    physical_response = response if response is not None else observed_response
                    self.acquisition_observer(
                        "post", physical_response.status_code if physical_response is not None else None,
                        transport_failed, receipt is not None,
                    )
                except Exception:
                    pass

    def _observe_deferral(self, host, reason, limit):
        if self.acquisition_observer is not None:
            try:
                self.acquisition_observer("request_deferral", reason)
            except Exception:
                pass
        if self.telemetry is not None:
            self.telemetry.emit(
                "workday_deferral", source=self.telemetry_source, host_id=self.telemetry.host_id(host),
                reason=reason, cooldown_until=limit.retry_at, hold_seconds=limit.hold_seconds,
            )

    def _observe_post(self, receipt, response, elapsed, delay, retry_at):
        try:
            status = response.status_code if response is not None else None
            header = response.headers.get("Retry-After") if response is not None else None
            if header is not None and retry_at is None:
                delay = retry_seconds(header, self.throttle.wall_clock())
            self.telemetry.finish(
                receipt[1], elapsed=self.throttle.clock() - receipt[0] if elapsed is None else elapsed,
                status=status, retry_after_present=header is not None, delay=delay, retry_at=retry_at,
            )
        except Exception:
            # Preserve the transport outcome if observation fails.
            pass
