"""Budget-based admission for the serial, optionally enabled Workday lane."""

from dataclasses import dataclass, field
from datetime import datetime, timedelta, timezone
from hashlib import sha256
import json
import math
from pathlib import Path
import time
from urllib.parse import urlsplit

from src.scraper.company_careers.adapters import workday
from src.scraper.company_careers.incremental import ResultAuthority
from src.scraper.company_careers.models import (
    AdapterError, CompanyScanResult, CompanyTarget, CoverageStatus, InventoryAuthority,
)
from src.scraper.company_careers.source_cooldown import _parse_timestamp, cooldown_active, source_health_key
from src.scraper.company_careers.workday_throttle import (
    CORRELATED_SPACING, HOST, LISTING, SPACING, WINDOW,
    WorkdayListingSession, WorkdayRateLimit, WorkdayThrottle,
)


MAX_LANE_POSTS = 1000
MAX_PROBE_POSTS = 200
MAX_LANE_SECONDS = 1200
DASHBOARD_WORKDAY_DEADLINE_SECONDS = 40 * 60
MAX_PAUSE_SECONDS = 2 * WINDOW
SCAN_INTERVAL_SECONDS = 6 * 60 * 60

# Approval binds the whole profile, including the scheduled evidence and traffic
# ceilings. Add a digest only in the rollout change that reviews those receipts.
APPROVED_PROFILE_SHA256: frozenset[str] = frozenset()


@dataclass(frozen=True)
class WorkdayAdmissionProfile:
    p90_post_seconds: float
    expected_posts: dict[str, int]
    unknown_board_posts: int
    lane_posts: int = MAX_LANE_POSTS
    probe_posts: int = MAX_PROBE_POSTS
    historical_post_floors: dict[str, int] = field(default_factory=dict)

    def __post_init__(self):
        if (
            type(self.p90_post_seconds) not in (int, float)
            or not 0 < self.p90_post_seconds <= MAX_LANE_SECONDS
            or type(self.lane_posts) is not int or not 1 <= self.lane_posts <= MAX_LANE_POSTS
            or type(self.probe_posts) is not int or not 1 <= self.probe_posts <= min(MAX_PROBE_POSTS, self.lane_posts)
            or type(self.unknown_board_posts) is not int or not 1 <= self.unknown_board_posts <= MAX_LANE_POSTS
            or not all(
                isinstance(costs, dict) and all(
                    isinstance(key, str) and key.startswith("workday:")
                    and type(posts) is int and 1 <= posts <= MAX_LANE_POSTS
                    for key, posts in costs.items()
                )
                for costs in (self.expected_posts, self.historical_post_floors)
            )
        ):
            raise ValueError("Invalid reviewed Workday admission profile")

    def post_estimate(self, key):
        # An old estimate cannot make a measured floor affordable.
        return max(self.expected_posts.get(key, self.unknown_board_posts),
                   self.historical_post_floors.get(key, 0))

    def has_cost_evidence(self, key):
        return key in self.expected_posts or key in self.historical_post_floors

    @classmethod
    def load_reviewed(cls, path: Path):
        """Read an exact, release-approved profile locally."""
        raw = path.read_bytes()
        if sha256(raw).hexdigest() not in APPROVED_PROFILE_SHA256:
            raise ValueError("The Workday admission profile has no release approval")
        data = json.loads(raw)
        if not isinstance(data, dict):
            raise ValueError("Invalid reviewed Workday admission profile")
        runs = data.pop("reviewed_scheduled_run_ids", [])
        if not isinstance(runs, list) or any(type(run) is not int or run < 1 for run in runs) or len(set(runs)) < 2:
            raise ValueError("Workday admission requires two reviewed scheduled telemetry runs")
        if not {"lane_posts", "probe_posts"} <= data.keys():
            raise ValueError("Workday admission requires reviewed lane and recovery POST ceilings")
        return cls(**data)


@dataclass(frozen=True)
class WorkdayCandidate:
    index: int
    target: CompanyTarget
    source_key: str
    host: str
    tier: str
    expected_posts: int
    rotation_rank: int


def _verified(target, host):
    if not HOST.fullmatch(host) or not target.workday_identity or target.inventory_authority != InventoryAuthority.AUTHORITATIVE:
        return False
    try:
        sites = workday._candidate_site_ids(target)
        expected = target.workday_identity.get("expected_workday_site", "").casefold()
        site = next((site for site in sites if site.casefold() == expected), None)
        return site is not None and workday._configured_identity_evidence(target, site, host)[0] == "validated"
    except (AdapterError, AttributeError, TypeError, ValueError):
        return False


def has_authoritative_workday_binding(target: CompanyTarget) -> bool:
    """Check the legacy adapter's route and authority prerequisites offline."""
    return (
        target.source_activation == "active"
        and workday.TENANT_RE.fullmatch(str(target.tenant or "")) is not None
        and workday.WD_SUBDOMAIN_RE.fullmatch(str(target.wd_subdomain or "")) is not None
        and _verified(target, workday._expected_workday_host(target))
    )


def order_workday_candidates(indexed_targets, state, as_of, profile):
    ordered = [(source_health_key(target), index, target) for index, target in indexed_targets]
    ordered.sort(key=lambda row: row[0])
    if not ordered:
        return []
    # Rotate the stable roster, including held boards. Eligibility changes do
    # not reset the cursor when a long hold expires or a source becomes warm.
    stride = max(1, len(ordered) // 2)
    while math.gcd(stride, len(ordered)) != 1:
        stride += 1
    offset = (int(as_of.timestamp()) // SCAN_INTERVAL_SECONDS * stride) % len(ordered)
    ordered = ordered[offset:] + ordered[:offset]
    warm, recovery, unverified = [], [], []
    for rank, (key, index, target) in enumerate(ordered):
        host = workday._expected_workday_host(target)
        expected = profile.post_estimate(key)
        if not has_authoritative_workday_binding(target):
            unverified.append(WorkdayCandidate(index, target, key, host, "unverified", expected, rank))
            continue
        success = _parse_timestamp(state.get(key, {}).get("last_successful_authoritative_inventory"))
        if success is not None and as_of - timedelta(hours=24) < success <= as_of:
            warm.append((success, WorkdayCandidate(index, target, key, host, "warm", expected, rank)))
        else:
            recovery.append(WorkdayCandidate(index, target, key, host, "recovery", expected, rank))
    warm.sort(key=lambda entry: (-entry[0].timestamp(), entry[1].expected_posts))
    # Give one rotating board first refusal regardless of estimate. Then
    # spend the remaining budget on the lowest-cost observed boards first.
    recovery[1:] = sorted(
        recovery[1:], key=lambda candidate: (
            not profile.has_cost_evidence(candidate.source_key), candidate.expected_posts,
        ),
    )
    return [candidate for _, candidate in warm] + recovery + unverified


class WorkdayLaneStopped(BaseException):
    """Unwind a collection at a lane bound, outside adapter retry handlers."""

    def __init__(self, reason):
        super().__init__(reason)
        self.reason = reason


def deferred_result(candidate, reason, *, cooldown_until=None):
    return CompanyScanResult(
        target=candidate.target,
        status=CoverageStatus.COOLDOWN_SKIPPED,
        scan_completeness_reason=reason,
        stop_reason=reason,
        scan_state="incomplete",
        source_health_code="cooldown_skipped",
        result_authority=ResultAuthority.INCOMPLETE,
        error_type=reason,
        provider_retry_at=cooldown_until,
    )


class WorkdayAdmission(WorkdayThrottle):
    def __init__(self, profile, *, deadline, clock=time.monotonic, wait=time.sleep, wall_clock=time.time):
        super().__init__(clock=clock, sleep=self._bounded_wait, wall_clock=wall_clock)
        self.profile = profile
        self.deadline = deadline
        self.wait = wait
        self.posts = self.probe_posts = 0
        self.pause_waited = 0.0
        self.probe_429s = 0
        self.warm_post_limit = profile.lane_posts
        self.warm_time_reserve = 0.0
        self.reserved_source = None
        self.early_probe_limit = None
        self.candidate = None
        self._latencies = []
        self._host_cooldowns = {}
        self.source_retry_at = None
        self.report_hold = None

    def session(self):
        return WorkdayBudgetSession(self)

    @property
    def remaining_seconds(self):
        return self.deadline - self.clock()

    @property
    def probe_stopped(self):
        return self.probe_429s >= 4

    def _bounded_wait(self, seconds):
        if seconds >= self.remaining_seconds:
            raise WorkdayLaneStopped("workday_lane_deadline")
        self.wait(seconds)

    def check_clock(self):
        if self.remaining_seconds <= 0:
            raise WorkdayLaneStopped("workday_lane_deadline")

    def seed_host_deadlines(self, candidates, source_health, as_of):
        for candidate in candidates:
            if not HOST.fullmatch(candidate.host):
                continue
            state = source_health.get(candidate.source_key)
            if cooldown_active(state, as_of=as_of):
                deadline = _parse_timestamp(state["cooldown_until"])
                previous = self._host_cooldowns.get(candidate.host)
                if previous is None or deadline > previous:
                    self._host_cooldowns[candidate.host] = deadline

    def reserve_recovery_capacity(self, candidates, source_health, as_of):
        """Protect one rotated, affordable recovery board under warm load."""
        warm = [candidate for candidate in candidates if candidate.tier == "warm"]
        rest = [candidate for candidate in candidates if candidate.tier != "warm"]
        ceiling = min(self.profile.probe_posts, self.profile.lane_posts // 2)
        seconds_per_post = max(SPACING, self.profile.p90_post_seconds)
        eligible = (
            candidate for candidate in rest
            if candidate.tier == "recovery" and candidate.expected_posts <= ceiling
            and candidate.expected_posts * seconds_per_post < self.remaining_seconds
            and not cooldown_active(source_health.get(candidate.source_key), as_of=as_of)
            and self.known_host_deadline(candidate.host) is None
        )
        reserved = min(eligible, key=lambda candidate: candidate.rotation_rank, default=None)
        if reserved is not None:
            self.reserved_source = reserved.source_key
            self.warm_post_limit -= reserved.expected_posts
            self.warm_time_reserve = reserved.expected_posts * seconds_per_post
            rest.remove(reserved)
            # Return to measured cost priority after the rotated opportunity.
            rest.sort(key=lambda candidate: (
                candidate.tier == "unverified",
                not self.profile.has_cost_evidence(candidate.source_key),
                candidate.expected_posts,
                candidate.rotation_rank,
            ))
            # Only take an early turn when a measured incumbent dominates
            # the lane and all warm work plus the trial fits. A stale probe
            # estimate must never borrow the incumbent allowance.
            cost = sum(c.expected_posts for c in warm) + reserved.expected_posts
            if (any(c.expected_posts * 2 > self.profile.lane_posts for c in warm)
                    and all(c.source_key in self.profile.expected_posts for c in [*warm, reserved])
                    and cost <= self.profile.lane_posts
                    and cost * seconds_per_post < self.remaining_seconds):
                self.early_probe_limit = reserved.expected_posts
                return [reserved, *warm, *rest]
            rest.insert(0, reserved)
        return warm + rest

    def release_recovery_reserve(self):
        self.early_probe_limit = None
        self.warm_post_limit = self.profile.lane_posts
        self.warm_time_reserve = 0.0
        self.reserved_source = None

    def known_host_deadline(self, host):
        seed = self._host_cooldowns.get(host)
        monotonic_deadline, retry_epoch = self._retry_at.get(host, (0, 0))
        if self.clock() < monotonic_deadline:
            try:
                current = datetime.fromtimestamp(retry_epoch, timezone.utc)
            except (OverflowError, OSError, ValueError):
                current = datetime.max.replace(tzinfo=timezone.utc)
            return max(seed, current) if seed else current
        if seed is not None and seed.timestamp() > self.wall_clock():
            return seed
        return None

    def remaining_posts(self):
        available = self.profile.lane_posts - self.posts
        if self.candidate.tier == "warm":
            return min(available, self.warm_post_limit - self.posts)
        return min(available, (self.early_probe_limit or self.profile.probe_posts) - self.probe_posts)

    def _check_budget(self):
        self.check_clock()
        if self.posts >= self.profile.lane_posts:
            raise WorkdayLaneStopped("workday_lane_post_budget")
        if self.candidate.tier == "warm" and (
            self.posts >= self.warm_post_limit
            or self.remaining_seconds <= self.warm_time_reserve
        ):
            raise WorkdayLaneStopped("workday_lane_recovery_reserve")
        if self.candidate.tier != "warm" and self.remaining_posts() <= 0:
            raise WorkdayLaneStopped("workday_lane_probe_budget")

    def start_source(self, candidate, source_health, as_of):
        self.candidate = candidate
        self.source_retry_at = None
        self._check_budget()
        if cooldown_active(source_health.get(candidate.source_key), as_of=as_of):
            raise WorkdayLaneStopped("cooldown_active")
        if self.known_host_deadline(candidate.host) is not None:
            raise WorkdayLaneStopped("workday_lane_host_cooldown")
        if candidate.tier == "unverified":
            raise WorkdayLaneStopped("workday_lane_unverified_identity")
        if candidate.tier != "warm" and self.probe_stopped:
            raise WorkdayLaneStopped("workday_lane_probe_429_stop")
        pause = max(0.0, self._paused_until - self.clock())
        if pause and pause + self.pause_waited > MAX_PAUSE_SECONDS:
            raise WorkdayLaneStopped("workday_lane_pause_budget")
        # A serial worker consumes one posting slot per request. Use the
        # reviewed p90 as a floor and raise it as this run observes slower I/O.
        samples = sorted(self._latencies)
        observed_p90 = samples[math.ceil(len(samples) * 0.9) - 1] if samples else 0.0
        latency = max(self.profile.p90_post_seconds, observed_p90)
        if candidate.expected_posts > self.remaining_posts():
            raise WorkdayLaneStopped("workday_lane_board_post_estimate")
        now = self.clock()
        ready = max(now + pause, self._next_start)
        paced = max(0, math.ceil((self._paced_until - ready) / max(CORRELATED_SPACING, latency)))
        slow_posts = min(candidate.expected_posts, paced)
        span = (
            ready - now + slow_posts * max(CORRELATED_SPACING, latency)
            + (candidate.expected_posts - slow_posts) * max(SPACING, latency)
        )
        remaining = self.remaining_seconds - (self.warm_time_reserve if candidate.tier == "warm" else 0)
        if span >= remaining:
            raise WorkdayLaneStopped("workday_lane_board_time_estimate")
        if pause:
            self._bounded_wait(pause)
            self.pause_waited += pause

    def admit(self, host):
        self._check_budget()
        if self.known_host_deadline(host) is not None:
            raise WorkdayLaneStopped("workday_lane_host_cooldown")
        super().admit(host)
        self._check_budget()
        self.posts += 1
        if self.candidate.tier != "warm":
            self.probe_posts += 1

    def observe_post(self, status, host_id, seconds):
        self._latencies.append(seconds)
        # Count real provider rejections across the whole lane. A 200 page
        # within a traversal that later receives 429 is not recovery evidence.
        if status == 429:
            self.probe_429s += 1

    def _record_hold(self, status, deadline):
        self.source_retry_at = deadline
        if self.report_hold is not None:
            self.report_hold(self.candidate.index, status, deadline)

    def observe_service_retry_after(self, host, header):
        deadline = super().observe_service_retry_after(host, header)
        if deadline is not None:
            self._record_hold(503, deadline)
        return deadline


class WorkdayBudgetSession(WorkdayListingSession):
    def remaining_listing_posts(self):
        return self.throttle.remaining_posts()

    def send(self, request, **kwargs):
        self.throttle.check_clock()
        if request.method == "POST":
            url = urlsplit(request.url)
            if not (url.scheme == "https" and HOST.fullmatch(url.hostname or "") and LISTING.fullmatch(url.path)):
                raise WorkdayLaneStopped("workday_lane_unmetered_route")
        return super().send(request, **kwargs)

    def send_admitted(self, request, **kwargs):
        # Requests also receives a bounded timeout. The supervising process
        # enforces the absolute deadline even for DNS or trickling bodies.
        if request.method != "POST":
            self.throttle.check_clock()
        remaining = max(0.001, self.throttle.remaining_seconds)
        kwargs["timeout"] = min(kwargs.get("timeout") or MAX_LANE_SECONDS, remaining)
        if request.method != "POST":
            return super().send_admitted(request, **kwargs)

        def honor_retry_after(response, **_kwargs):
            host = urlsplit(request.url).hostname
            retry_after = response.headers.get("Retry-After")
            if response.status_code == 429:
                _, self.rejection_deadline = self.throttle.throttled(host, retry_after)
                error = WorkdayRateLimit(
                    "Workday HTTP 429", retry_at=self.rejection_deadline,
                    physical_response=response, request=request,
                )
                self.throttle._record_hold(429, error.retry_at)
                response.close()
                raise error

        request.register_hook("response", honor_retry_after)
        try:
            return super().send_admitted(request, **kwargs)
        finally:
            request.deregister_hook("response", honor_retry_after)
