"""Deterministic Workday admission, real adapter integration, and deadline tests."""

from datetime import timedelta
from hashlib import sha256
import json
import time
from urllib.parse import urlsplit

import pytest
import requests

from scripts import update_student_dashboard
from src.scraper.company_careers import workday_admission, workday_lane
from src.scraper.company_careers.source_cooldown import reconcile_source_health, source_health_key
from src.scraper.company_careers.workday_admission import (
    WorkdayAdmission, WorkdayAdmissionProfile, WorkdayLaneStopped, order_workday_candidates,
)
from tests.test_phase4_workday_protocol import item as listing_item
from tests.test_workday_telemetry import AS_OF, fake_response, workday_target
from tests.workday_resumption_worker import deliver_then_stall


class Clock:
    elapsed = 0.0

    def now(self):
        return self.elapsed

    def sleep(self, seconds):
        self.elapsed += seconds

    def wall(self):
        return AS_OF.timestamp() + self.elapsed


def admission(profile, clock, deadline=1500):
    return WorkdayAdmission(profile, deadline=deadline, clock=clock.now, wait=clock.sleep, wall_clock=clock.wall)


def candidates(names, profile, state=None, *, as_of=AS_OF):
    return order_workday_candidates(list(enumerate(map(workday_target, names))), state or {}, as_of, profile)


def url(board):
    return f"https://{board.host}/wday/cxs/{board.target.tenant}/External/jobs"


def test_dashboard_workflow_passes_optional_review_settings_only_to_the_update_step():
    from pathlib import Path

    import yaml

    workflow = yaml.safe_load(Path(".github/workflows/hourly-job-radar.yml").read_text())
    steps = workflow["jobs"]["update-student-dashboard"]["steps"]
    update, = (step for step in steps if step["name"] == "Update student dashboard")
    flags = ("PING_WORKDAY_ADAPTIVE_SCHEDULER", "PING_WORKDAY_REVIEWED_PROFILE")
    for flag in flags:
        assert update["env"][flag] == "${{ vars." + flag + " }}"
        assert all(flag not in step.get("env", {}) for step in steps if step is not update)


def test_review_gate_requires_explicit_flag_and_exact_profile_approval(monkeypatch, tmp_path):
    dashboard = update_student_dashboard
    args = dashboard.parse_args(["--skip-sheets"])
    assert dashboard.build_pipeline(args, [], None).company_careers_scanner.workday_lane is None
    monkeypatch.setenv("PING_WORKDAY_ADAPTIVE_SCHEDULER", "true")
    monkeypatch.delenv("PING_WORKDAY_REVIEWED_PROFILE", raising=False)
    with pytest.raises(ValueError, match="reviewed telemetry"):
        dashboard.run_update(args)

    path = tmp_path / "review.json"
    config = dict(
        p90_post_seconds=1.1, expected_posts={}, unknown_board_posts=3,
        lane_posts=33, probe_posts=12, reviewed_scheduled_run_ids=[46589746138, 46721844359],
    )
    path.write_text(json.dumps(config))
    monkeypatch.setenv("PING_WORKDAY_REVIEWED_PROFILE", str(path))
    with pytest.raises(ValueError, match="no release approval"):
        dashboard.run_update(args)
    config["reviewed_scheduled_run_ids"] = [5, 6]
    path.write_text(json.dumps(config))
    with pytest.raises(ValueError, match="no release approval"):
        WorkdayAdmissionProfile.load_reviewed(path)

    def approve_fixture():
        monkeypatch.setattr(
            workday_admission, "APPROVED_PROFILE_SHA256",
            frozenset({sha256(path.read_bytes()).hexdigest()}),
        )

    approve_fixture()
    assert WorkdayAdmissionProfile.load_reviewed(path).p90_post_seconds == 1.1
    path.write_text(json.dumps({**config, "probe_posts": 13}))
    with pytest.raises(ValueError, match="no release approval"):
        WorkdayAdmissionProfile.load_reviewed(path)

    path.write_text(json.dumps({**config, "reviewed_scheduled_run_ids": [5, 5]}))
    approve_fixture()
    with pytest.raises(ValueError, match="two reviewed"):
        WorkdayAdmissionProfile.load_reviewed(path)

    for forbidden in ({"probe_posts": 201}, {"lane_posts": 1001}, {"p90_post_seconds": float("nan")}):
        path.write_text(json.dumps({**config, **forbidden}))
        approve_fixture()
        with pytest.raises(ValueError, match="Invalid reviewed"):
            WorkdayAdmissionProfile.load_reviewed(path)


@pytest.mark.parametrize("flag", [None, "false"])
def test_disabled_dashboard_does_not_load_profile(monkeypatch, flag):
    class ReachedLegacyInitialization(Exception):
        pass

    def initialize_store(**_kwargs):
        raise ReachedLegacyInitialization

    if flag is None:
        monkeypatch.delenv("PING_WORKDAY_ADAPTIVE_SCHEDULER", raising=False)
    else:
        monkeypatch.setenv("PING_WORKDAY_ADAPTIVE_SCHEDULER", flag)
    monkeypatch.setenv("PING_WORKDAY_REVIEWED_PROFILE", "/unused-profile.json")
    monkeypatch.setattr(update_student_dashboard, "load_target_companies", lambda **_kwargs: [])
    monkeypatch.setattr(update_student_dashboard.SupabaseJobStore, "from_env", initialize_store)
    with pytest.raises(ReachedLegacyInitialization):
        update_student_dashboard.run_update(update_student_dashboard.parse_args(["--skip-sheets"]))


def test_over_16_fit_and_rotation_covers_whole_stable_eligible_roster():
    profile = WorkdayAdmissionProfile(0.25, {}, 1, lane_posts=25, probe_posts=25)
    names = [f"tenant-{index}" for index in range(40)]
    heads = set()
    for scan in range(len(names)):
        start = AS_OF + timedelta(hours=6 * scan)
        queue = candidates(names, profile, as_of=start)
        heads.add(queue[0].target.name)
        if scan != 0:
            continue
        timing = Clock()
        policy = admission(profile, timing)
        for board in queue[:25]:
            policy.start_source(board, {}, start)
            policy.admit(board.host)
            policy.observe_post(200, board.host, 0.25)
        assert policy.posts == policy.probe_posts == 25
        with pytest.raises(WorkdayLaneStopped, match="lane_post_budget"):
            policy.start_source(queue[25], {}, start)
    assert heads == set(names)


def test_post_and_runtime_budgets_defer_large_estimate_and_allow_small_fit():
    timing = Clock()
    large = workday_target("large")
    small = workday_target("small")
    profile = WorkdayAdmissionProfile(3.0, {source_health_key(large): 6}, 1, lane_posts=50, probe_posts=10)
    policy = admission(profile, timing, deadline=12)
    boards = {item.target.name: item for item in order_workday_candidates([(0, large), (1, small)], {}, AS_OF, profile)}
    with pytest.raises(WorkdayLaneStopped, match="board_time_estimate"):
        policy.start_source(boards["large"], {}, AS_OF)
    policy.start_source(boards["small"], {}, AS_OF)
    policy.admit(boards["small"].host)
    timing.sleep(12)
    with pytest.raises(WorkdayLaneStopped, match="lane_deadline"):
        policy.admit(boards["small"].host)
    assert policy.probe_posts == policy.posts == 1


def test_probe_stop_uses_physical_status_and_preserves_provider_pauses():
    timing = Clock()
    profile = WorkdayAdmissionProfile(0.25, {}, 1)
    policy = admission(profile, timing)
    first, second, third, fourth, fifth = candidates([f"tenant-{i}" for i in range(5)], profile)
    for board in (first, second, third, fourth):
        policy.start_source(board, {}, AS_OF)
        policy.admit(board.host)
        policy.throttled(board.host, "120")
        policy.observe_post(429, board.host, 0.25)
    assert policy.pause_waited == 60
    assert policy.probe_stopped and policy.posts == 4
    with pytest.raises(WorkdayLaneStopped, match="probe_429_stop"):
        policy.start_source(fifth, {}, AS_OF)
    assert policy.known_host_deadline(fourth.host) > AS_OF + timedelta(seconds=130)


def test_partial_successes_do_not_reset_the_recovery_stop():
    profile = WorkdayAdmissionProfile(1.0, {}, 1)
    policy = admission(profile, Clock())
    first, second, third = candidates(["first", "second", "third"], profile)
    policy.start_source(first, {}, AS_OF)
    for host in (first.host, second.host, first.host):
        policy.observe_post(200, host, 1.0)
        policy.observe_post(429, host, 1.0)
    assert not policy.probe_stopped
    policy.observe_post(200, second.host, 1.0)
    policy.observe_post(429, second.host, 1.0)
    assert policy.probe_stopped
    with pytest.raises(WorkdayLaneStopped, match="probe_429_stop"):
        policy.start_source(third, {}, AS_OF)


def test_warm_queue_cannot_use_post_slots_reserved_for_rotating_recovery():
    profile = WorkdayAdmissionProfile(1.0, {}, 2, lane_posts=8, probe_posts=2)
    names = ["warm-a", "warm-b", "warm-c", "warm-d", "recovery"]
    states = {
        source_health_key(workday_target(name)): {"last_successful_authoritative_inventory": AS_OF.isoformat()}
        for name in names[:-1]
    }
    policy = admission(profile, Clock())
    queue = policy.reserve_recovery_capacity(candidates(names, profile, states), states, AS_OF)
    for warm in queue[:3]:
        policy.start_source(warm, states, AS_OF)
        policy.admit(warm.host)
        policy.admit(warm.host)
    with pytest.raises(WorkdayLaneStopped, match="recovery_reserve"):
        policy.start_source(queue[3], states, AS_OF)
    recovery = queue[-1]
    policy.start_source(recovery, states, AS_OF)
    policy.admit(recovery.host)
    policy.admit(recovery.host)
    assert policy.posts == 8 and policy.probe_posts == 2


def test_shared_pause_that_cannot_fit_does_not_dispatch():
    timing = Clock()
    profile = WorkdayAdmissionProfile(1.0, {}, 1)
    policy = admission(profile, timing, deadline=30)
    first, second, third = candidates(["first", "second", "third"], profile)
    for board in (first, second):
        policy.start_source(board, {}, AS_OF)
        policy.admit(board.host)
        policy.throttled(board.host, "3600")
        policy.observe_post(429, board.host, 1.0)
    with pytest.raises(WorkdayLaneStopped, match="board_time_estimate"):
        policy.start_source(third, {}, AS_OF)
    assert policy.posts == 2
    assert policy.pause_waited == 0
    assert policy.known_host_deadline(first.host) == AS_OF + timedelta(hours=1)


def test_persisted_host_deadline_applies_to_other_exact_sources_and_defers_without_post():
    timing = Clock()
    shared = [workday_target(name, tenant="same-tenant") for name in ("first", "second")]
    first_key = source_health_key(shared[0])
    states = {first_key: {"cooldown_until": (AS_OF + timedelta(seconds=360)).isoformat()}}
    profile = WorkdayAdmissionProfile(1.0, {}, 1)
    policy = admission(profile, timing)
    boards = order_workday_candidates(list(enumerate(shared)), states, AS_OF, profile)
    policy.seed_host_deadlines(boards, states, AS_OF)
    for board in boards:
        expected = "cooldown_active" if board.source_key == first_key else "host_cooldown"
        with pytest.raises(WorkdayLaneStopped, match=expected):
            policy.start_source(board, states, AS_OF)
    assert policy.posts == 0


def test_existing_adapter_finalizes_warm_and_denies_authority_to_stopped_probes(monkeypatch):
    profile = WorkdayAdmissionProfile(0.25, {}, 1)
    targets = [workday_target(name) for name in ("warm", "restricted-1", "restricted-2", "restricted-3", "restricted-4", "restricted-5")]
    state = {source_health_key(targets[0]): {"last_successful_authoritative_inventory": AS_OF.isoformat()}}
    boards = order_workday_candidates(list(enumerate(targets)), state, AS_OF, profile)
    clock = Clock()
    budget = admission(profile, clock)
    monkeypatch.setattr(workday_lane, "WorkdayAdmission", lambda *_args, **_kwargs: budget)
    sent = []

    def dispatch(adapter, request, **kwargs):
        name = urlsplit(request.url).hostname.split(".")[0]
        sent.append(name)
        clock.sleep(0.25)
        return fake_response(request, 200 if name == "warm" else 429, retry_after="180" if name != "warm" else None)

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)

    class Pipe:
        messages = []

        def __enter__(self):
            return self

        def __exit__(self, *args):
            return None

        def send(self, item):
            self.messages.append(item)

    pipe = Pipe()
    workday_lane._run_isolated_lane(
        pipe, 1500, candidates=boards, profile=profile, states=state, as_of=AS_OF, timeout=60, mappings=[],
        scan_options=dict(keywords=None, locations=None, max_jobs_per_company=None, job_filter=None,
                          location_filter=None, browser_batch=None, browser_batch_error=None),
    )
    results = [result for kind, (_, result) in (m for m in pipe.messages if m[0] == "result")]
    assert len(results) == 6 and sent[0] == "warm" and len(sent) == 5
    assert results[0].authoritative_for_absence
    assert all(not result.authoritative_for_absence for result in results[1:])
    assert results[-1].stop_reason == "workday_lane_probe_429_stop"
    rows = reconcile_source_health(results, state, as_of=AS_OF)
    assert {row["company"] for row in rows} == set(sent)
    assert all(row["cooldown_until"] for row in rows[1:])
    assert sum(kind == "post_started" for kind, _ in pipe.messages) == 5
    assert sum(kind == "provider_hold" for kind, _ in pipe.messages) == 4


def test_mid_pagination_429_abandons_the_traversal_and_honors_retry_after(monkeypatch):
    profile = WorkdayAdmissionProfile(1.0, {}, 2)
    board = candidates(["mid"], profile)[0]
    clock = Clock()
    budget = admission(profile, clock)
    monkeypatch.setattr(workday_lane, "WorkdayAdmission", lambda *_args, **_kwargs: budget)
    offsets = []

    def dispatch(adapter, request, **kwargs):
        body = json.loads(request.body)
        offsets.append(body["offset"])
        if len(offsets) == 2:
            return fake_response(request, 429, retry_after="180")
        response = fake_response(request, 200)
        response._content = json.dumps({
            "total": 40, "jobPostings": [listing_item(index) for index in range(20)], "facets": [],
        }).encode()
        return response

    class Pipe:
        def __init__(self):
            self.messages = []

        def __enter__(self):
            return self

        def __exit__(self, *args):
            return None

        def send(self, item):
            self.messages.append(item)

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    pipe = Pipe()
    workday_lane._run_isolated_lane(
        pipe, 1200, candidates=[board], profile=profile, states={}, as_of=AS_OF,
        timeout=60, mappings=[],
        scan_options=dict(keywords=None, locations=None, max_jobs_per_company=None,
                          job_filter=None, location_filter=None, browser_batch=None, browser_batch_error=None),
    )
    result = next(value[1] for kind, value in pipe.messages if kind == "result")
    assert offsets == [0, 20]
    assert result.error_type == "rate_limited"
    assert not result.authoritative_for_absence
    assert result.provider_retry_at == (AS_OF + timedelta(seconds=181)).isoformat()


def test_retry_after_on_503_is_applied_before_body_and_blocks_same_host(monkeypatch):
    timing = Clock()
    profile = WorkdayAdmissionProfile(1.0, {}, 1)
    policy = admission(profile, timing)
    board = candidates(["first"], profile)[0]
    calls = []

    def dispatch(adapter, request, **kwargs):
        calls.append(request.url)
        return fake_response(request, 503, retry_after="120")

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    policy.start_source(board, {}, AS_OF)
    assert policy.session().post(url(board), timeout=60).status_code == 503
    assert policy.source_retry_at == (AS_OF + timedelta(seconds=120)).isoformat()
    with pytest.raises(WorkdayLaneStopped, match="host_cooldown"):
        policy.start_source(board, {}, AS_OF)
    assert calls == [url(board)]


def test_no_request_dispatched_after_probe_budget_or_wrong_route(monkeypatch):
    timing = Clock()
    profile = WorkdayAdmissionProfile(1.0, {}, 1, lane_posts=5, probe_posts=1)
    policy = admission(profile, timing)
    board = candidates(["first"], profile)[0]
    calls = []

    def dispatch(adapter, request, **kwargs):
        calls.append(request.url)
        return fake_response(request, 200)

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    policy.start_source(board, {}, AS_OF)
    with pytest.raises(WorkdayLaneStopped, match="unmetered_route"):
        policy.session().post("https://example.com/another", timeout=60)
    session = policy.session()
    session.post(url(board), timeout=60)
    with pytest.raises(WorkdayLaneStopped, match="probe_budget"):
        session.post(url(board), timeout=60)
    assert calls == [url(board)]


def test_process_deadline_kills_stalled_work_without_dropping_delivered_results():
    before = time.monotonic()
    result = list(workday_lane._deadline_messages(deliver_then_stall, seconds=8, kwargs={}))
    assert result == ["first result"]
    assert time.monotonic() - before < 12


def test_dashboard_spawn_keeps_filters_and_defers_unverified_sources():
    dashboard = update_student_dashboard
    args = dashboard.parse_args(["--skip-sheets"])
    target = workday_target("unverified")
    target.workday_identity = {}
    lane = workday_lane.WorkdayLane(WorkdayAdmissionProfile(1.0, {}, 1))
    pipeline = dashboard.build_pipeline(args, [target], None, workday_lane=lane)
    report = pipeline.company_careers_scanner.scan(
        job_filter=pipeline.company_careers_job_filter,
        location_filter=pipeline.company_careers_location_filter,
    )
    assert report.results[0].stop_reason == "workday_lane_unverified_identity"
    assert not report.results[0].authoritative_for_absence


@pytest.mark.parametrize("status", [429, 503])
def test_worker_exit_preserves_already_observed_provider_deadline(monkeypatch, status):
    profile = WorkdayAdmissionProfile(1.0, {}, 1)
    board = candidates(["first"], profile)[0]
    deadline = (AS_OF + timedelta(hours=32)).isoformat()
    monkeypatch.setattr(workday_lane, "_deadline_messages", lambda *args, **kwargs: iter([
        ("provider_hold", (board.index, status, deadline)),
    ]))
    results = list(workday_lane.WorkdayLane(profile).scan([board], {}, AS_OF, 60, [], {}, None))
    result = results[0][1]
    assert not result.authoritative_for_absence
    assert result.provider_retry_at == deadline
    assert reconcile_source_health([result], {}, as_of=AS_OF)[0]["cooldown_until"] == deadline


def test_spawned_lane_accepts_dashboard_filters_and_preserves_cooldown():
    from src.scraper.company_careers.candidate_profile import load_candidate_profile
    from src.scraper.company_careers.student_roles import (
        build_student_job_filter,
        build_student_location_filter,
        student_search_query,
    )

    profile = WorkdayAdmissionProfile(1.0, {}, 1)
    board = candidates(["held-board"], profile)[0]
    states = {board.source_key: {"cooldown_until": (AS_OF + timedelta(days=1)).isoformat()}}
    options = dict(
        keywords=student_search_query(False),
        locations=["Canada"], max_jobs_per_company=None,
        job_filter=build_student_job_filter(candidate_profile=load_candidate_profile()),
        location_filter=build_student_location_filter(locations=["Canada"]),
        browser_batch=None, browser_batch_error=None,
    )
    results = list(workday_lane.WorkdayLane(profile).scan(
        [board], states, AS_OF, 60, [], options, None,
    ))
    assert len(results) == 1
    assert results[0][1].stop_reason == "cooldown_active"
    assert not results[0][1].authoritative_for_absence


def test_held_rotated_head_does_not_give_reserved_turn_to_cheapest_board():
    names = ["a", "b", "c"]
    initial = WorkdayAdmissionProfile(0.25, {}, 1)
    first, second, third = candidates(names, initial)
    state = {first.source_key: {"cooldown_until": (AS_OF + timedelta(hours=1)).isoformat()}}
    profile = WorkdayAdmissionProfile(
        0.25, {second.source_key: 3, third.source_key: 1}, 1,
        lane_posts=10, probe_posts=5,
    )
    policy = admission(profile, Clock())
    queue = candidates(names, profile, state)
    assert [board.source_key for board in queue] == [
        first.source_key, third.source_key, second.source_key,
    ]
    scheduled = policy.reserve_recovery_capacity(queue, state, AS_OF)

    assert scheduled[0].source_key == second.source_key
    assert policy.reserved_source == second.source_key
    assert policy.warm_post_limit == 7


def test_unused_recovery_reserve_is_returned_to_warm_boards_before_other_probes(monkeypatch):
    names = ["warm-a", "warm-b", "recovery"]
    states = {
        source_health_key(workday_target(name)): {"last_successful_authoritative_inventory": AS_OF.isoformat()}
        for name in names[:2]
    }
    profile = WorkdayAdmissionProfile(
        0.25, {source_health_key(workday_target(name)): 3 for name in names[:2]}, 2,
        lane_posts=5, probe_posts=3,
    )
    clock = Clock()
    policy = admission(profile, clock)
    monkeypatch.setattr(workday_lane, "WorkdayAdmission", lambda *_args, **_kwargs: policy)
    sent = []

    def dispatch(adapter, request, **kwargs):
        sent.append(urlsplit(request.url).hostname.split(".")[0])
        return fake_response(request, 200)

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    messages = []

    class Pipe:
        def __enter__(self):
            return self

        def __exit__(self, *_args):
            return None

        def send(self, item):
            messages.append(item)

    workday_lane._run_isolated_lane(
        Pipe(), 1500, candidates=candidates(names, profile, states),
        profile=profile, states=states, as_of=AS_OF, timeout=20, mappings=[],
        scan_options=dict(keywords=None, locations=None, max_jobs_per_company=None,
                          job_filter=None, location_filter=None, browser_batch=None,
                          browser_batch_error=None),
    )

    assert sent == ["warm-a", "recovery", "warm-b"]
    results = [result for kind, (_, result) in (item for item in messages if item[0] == "result")]
    assert len(results) == 3 and all(result.authoritative_for_absence for result in results)
    assert policy.posts == 3 and policy.probe_posts == 1


def test_measured_dominant_board_and_bounded_early_turn_both_fit():
    keys = [source_health_key(workday_target(name)) for name in ("large", "small")]
    profile = WorkdayAdmissionProfile(
        1, dict(zip(keys, (107, 1))), 1, lane_posts=392, probe_posts=16,
        historical_post_floors={keys[0]: 352},
    )
    states = {keys[0]: {"last_successful_authoritative_inventory": AS_OF.isoformat()}}
    policy = admission(profile, Clock())
    queue = candidates(["large", "small"], profile, states)
    probe, incumbent = policy.reserve_recovery_capacity(queue, states, AS_OF)
    assert incumbent.expected_posts == 352 and probe.tier == "recovery"
    policy.start_source(probe, states, AS_OF)
    policy.admit(probe.host)
    with pytest.raises(WorkdayLaneStopped, match="probe_budget"):
        policy.admit(probe.host)
    policy.release_recovery_reserve()
    policy.start_source(incumbent, states, AS_OF)
    for _ in range(352):
        policy.admit(incumbent.host)
    assert policy.posts == 353 and policy.remaining_posts() == 39
