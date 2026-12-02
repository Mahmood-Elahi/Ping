#!/usr/bin/env python3
"""Replay Workday admission against synthetic provider responses. No HTTP I/O."""

import argparse
from collections import Counter
from datetime import datetime, timedelta, timezone
from hashlib import sha256
import json
import math
from pathlib import Path
from statistics import median
import sys

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from src.scraper.company_careers.adapters.workday import PAGE_SIZE
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.source_cooldown import source_health_key
from src.scraper.company_careers.workday_admission import (
    MAX_LANE_POSTS, MAX_LANE_SECONDS, MAX_PROBE_POSTS, WorkdayAdmission, WorkdayAdmissionProfile,
    WorkdayLaneStopped, order_workday_candidates,
)


BASE_TIME = datetime(2026, 11, 30, tzinfo=timezone.utc)
FIXTURE = ROOT / "reports" / "workday-adaptive-admission" / "historical-job-counts.json"
UNKNOWN_POSTS = 12


def page_floor(jobs):
    return max(1, math.ceil(jobs / PAGE_SIZE))


def simulate_run(
    targets, fixture, state, *, as_of, latency, failure_percent, offered=None,
    provider_wide=False, lane_posts=MAX_LANE_POSTS,
):
    counts = fixture["warm_jobs"] | fixture["historical_recovery_jobs"]
    known_costs = {target.name: page_floor(counts[target.name]) for _, target in targets if target.name in counts}
    profile = WorkdayAdmissionProfile(
        latency, {source_health_key(target): known_costs[target.name]
                  for _, target in targets if target.name in known_costs}, UNKNOWN_POSTS,
        lane_posts=lane_posts, probe_posts=min(MAX_PROBE_POSTS, lane_posts),
    )
    elapsed = 0.0

    def wait(seconds):
        nonlocal elapsed
        elapsed += seconds

    policy = WorkdayAdmission(
        profile, deadline=MAX_LANE_SECONDS, clock=lambda: elapsed, wait=wait,
        wall_clock=lambda: as_of.timestamp() + elapsed,
    )
    candidates = order_workday_candidates(targets, state, as_of, profile)
    policy.seed_host_deadlines(candidates, state, as_of)
    candidates = policy.reserve_recovery_capacity(candidates, state, as_of)
    outcomes = Counter()
    recovery_offered = 0
    updates = {}
    warm_completed = recovery_completed = 0
    for candidate in candidates:
        if candidate.tier == "unverified":
            continue
        source = candidate.target.name
        if candidate.tier == "recovery":
            recovery_offered += 1
            if offered is not None and recovery_offered > offered:
                outcomes["offer_limit"] += 1
                continue
        try:
            policy.start_source(candidate, state, as_of)
            draw = int.from_bytes(sha256(f"{candidate.host}:{as_of.isoformat()}".encode()).digest()[:4], "big")
            restrict = source not in fixture["warm_jobs"] and (
                provider_wide or draw % 100 < failure_percent
            )
            # Model a 429 after earlier successful pages, as observed in #437.
            successful_before_429 = 0 if provider_wide else min(4, candidate.expected_posts - 1)
            total_posts = successful_before_429 + 1 if restrict else candidate.expected_posts
            for index in range(total_posts):
                policy.admit(candidate.host)
                wait(min(latency, policy.remaining_seconds))
                policy.check_clock()
                policy.observe_post(429 if restrict and index == total_posts - 1 else 200, candidate.host, latency)
            if restrict:
                _, retry_at = policy.throttled(candidate.host, "120")
                updates[candidate.source_key] = dict(
                    state.get(candidate.source_key, {}),
                    cooldown_until=datetime.fromtimestamp(retry_at, timezone.utc).isoformat(),
                )
                outcomes["429"] += 1
            elif source in known_costs:
                warm_completed += candidate.tier == "warm"
                recovery_completed += candidate.tier == "recovery"
                updates[candidate.source_key] = {"last_successful_authoritative_inventory": as_of.isoformat()}
            else:
                outcomes["unknown_incomplete"] += 1
        except WorkdayLaneStopped as stopped:
            outcomes[stopped.reason] += 1
    retained_other = fixture["baseline_complete"] - len(fixture["warm_jobs"])
    return {
        "physical_posts": policy.posts, "probe_posts": policy.probe_posts,
        "estimated_seconds": round(elapsed, 2), "warm_complete": warm_completed,
        "recovery_complete": recovery_completed, "per_run_complete": retained_other + warm_completed + recovery_completed,
        "deferred": sum(value for key, value in outcomes.items() if key == "offer_limit" or key.startswith("workday_lane_") or key == "cooldown_active"),
        "physical_429": outcomes["429"], "outcomes": dict(outcomes),
    }, updates


def summarize(runs):
    return {key: {"min": min(values), "median": median(values), "max": max(values)}
            for key in ("physical_posts", "probe_posts", "estimated_seconds", "recovery_complete",
                        "per_run_complete", "deferred", "physical_429")
            if (values := [run[key] for run in runs])}


def build_results(fixture):
    targets = [(i, target) for i, target in enumerate(load_target_companies(apply_reliability_repairs=True))
               if target.platform == "workday"]
    names = fixture["warm_jobs"] | fixture["historical_recovery_jobs"]
    assert set(names) | set(fixture["other_identity_bearing_recovery"]) == {
        target.name for _, target in targets if target.workday_identity
    }
    warm_keys = [source_health_key(target) for _, target in targets if target.name in fixture["warm_jobs"]]
    cold = lambda as_of: {key: {"last_successful_authoritative_inventory": as_of.isoformat()} for key in warm_keys}
    scenarios = [("healthy", 0, False), ("spread_5pct", 5, False), ("spread_10pct", 10, False),
                 ("spread_20pct", 20, False), ("provider_wide", 100, True)]
    slots = [BASE_TIME + timedelta(hours=6 * index) for index in range(len(targets))]
    comparison = {}
    for name, failure, provider_wide in scenarios:
        comparison[name] = {}
        for offered in (16, 32, 48, None):
            runs = [simulate_run(targets, fixture, cold(as_of), as_of=as_of, latency=1.5,
                                 failure_percent=failure, offered=offered, provider_wide=provider_wide)[0]
                    for as_of in slots]
            comparison[name][str(offered) if offered is not None else "all"] = summarize(runs)
    held_keys = [source_health_key(target) for _, target in targets
                 if target.name in fixture["source_cooldown_skips_in_baseline"]]
    with_cooldowns = []
    for as_of in slots:
        states = cold(as_of)
        states.update({key: {"cooldown_until": (as_of + timedelta(hours=6)).isoformat()} for key in held_keys})
        with_cooldowns.append(simulate_run(targets, fixture, states, as_of=as_of, latency=1.5, failure_percent=0)[0])
    steady = {}
    def run_sequence(latency, failure, provider_wide=False, lane_posts=MAX_LANE_POSTS):
        runs = []
        state = cold(BASE_TIME)
        for as_of in slots[:12]:
            result, updates = simulate_run(
                targets, fixture, state, as_of=as_of, latency=latency, failure_percent=failure,
                provider_wide=provider_wide, lane_posts=lane_posts,
            )
            state.update(updates)
            runs.append(result)
        return {
            "complete_by_run": [run["per_run_complete"] for run in runs],
            "runs_at_least_400": sum(run["per_run_complete"] >= 400 for run in runs),
            "last_8_runs": summarize(runs[4:]),
        }

    for latency in (0.5, 1.5, 3.0, 4.5):
        for name, failure, provider_wide in scenarios:
            steady[f"{latency}s_{name}"] = run_sequence(latency, failure, provider_wide)
    traffic = {
        str(cap): {
            "healthy": run_sequence(1.5, 0, lane_posts=cap),
            "spread_10pct": run_sequence(1.5, 10, lane_posts=cap),
        }
        for cap in (33, 100, 200, 340, 400, 500, 750, MAX_LANE_POSTS)
    }
    sizes = sorted(map(page_floor, fixture["historical_recovery_jobs"].values()))
    return {
        "simulation_assumptions": {
            "board_cost": "historical job count divided by CXS page size, rounded up, minimum one",
            "historical_name_join_count": len(sizes), "unknown_board_posts": UNKNOWN_POSTS,
            "comparison_latency_seconds": 1.5, "rotation_samples": len(slots),
            "fault_model": "up to four successful pages before each spread 429; the first POST fails during provider-wide restriction",
            "constant_other_complete": fixture["baseline_complete"] - len(warm_keys),
            "current_holds": "cold comparisons assume observed source cooldowns have expired",
        },
        "historical_page_floor": {
            "warm_posts": sum(map(page_floor, fixture["warm_jobs"].values())),
            "cheapest_31_recovery_posts": sum(sizes[:31]),
            "maximum_recovered_at_200_posts": sum(sum(sizes[:index + 1]) <= MAX_PROBE_POSTS for index in range(len(sizes))),
            "all_name_join_posts": sum(sizes),
            "needed_from_run_436": 400 - 366,
            "cheapest_34_recovery_posts": sum(sizes[:34]),
            "needed_from_run_437": 400 - 358,
            "shortfall_if_all_39_recover_from_run_437": 400 - 358 - len(sizes),
        },
        "cold_single_run": comparison,
        "cold_healthy_with_baseline_cooldown_skips": summarize(with_cooldowns),
        "twelve_run_steady_state": steady,
        "lane_traffic_sensitivity_at_1_5_seconds": traffic,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    payload = build_results(json.loads(FIXTURE.read_text(encoding="utf-8")))
    rendered = json.dumps(payload, indent=2, sort_keys=True) + "\n"
    if args.output:
        args.output.write_text(rendered, encoding="utf-8")
    else:
        print(rendered, end="")


if __name__ == "__main__":
    main()
