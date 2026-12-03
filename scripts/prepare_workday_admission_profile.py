"""Prepare an unsigned adaptive Workday pilot from reviewed offline receipts."""

from __future__ import annotations

import argparse
import csv
from dataclasses import asdict
import json
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))

from src.scraper.company_careers.workday_admission import WorkdayAdmissionProfile


def prepare(receipts, historical_floors, *, lane_posts, probe_posts, unknown_board_posts):
    scheduled = [receipt for receipt in receipts if receipt["trigger"] == "schedule"]
    ids = [receipt["run_id"] for receipt in scheduled]
    if len(ids) < 2 or len(set(ids)) != len(ids) or any(type(i) is not int or i < 1 for i in ids):
        raise ValueError("Two distinct, reviewed scheduled Workday telemetry receipts are required")

    expected_posts = {}
    largest_warm_load = 0
    for receipt in scheduled:
        costs = receipt["complete_post_counts"]
        if (
            not costs
            or len(costs) != receipt["workday_complete"]
            or type(receipt["physical_posts"]) is not int
            or any(type(count) is not int or count < 1 for count in costs.values())
            or sum(costs.values()) + len(receipt["rejects"]) > receipt["physical_posts"]
        ):
            raise ValueError(f"Inconsistent physical receipts for run {receipt['run_id']}")
        largest_warm_load = max(largest_warm_load, sum(costs.values()))
        for key, count in costs.items():
            expected_posts[key] = max(count, expected_posts.get(key, 0))

    if lane_posts > min(receipt["physical_posts"] for receipt in scheduled):
        raise ValueError("Pilot lane exceeds the observed POST count in a reviewed scheduled run")
    if lane_posts - probe_posts < largest_warm_load:
        raise ValueError("Pilot ceilings leave fewer POSTs than the largest observed complete-board load")

    profile = WorkdayAdmissionProfile(
        p90_post_seconds=max(receipt["p90_post_seconds"] for receipt in scheduled),
        expected_posts=expected_posts,
        historical_post_floors={
            key: floor for key, floor in historical_floors.items() if key not in expected_posts
        },
        unknown_board_posts=unknown_board_posts,
        lane_posts=lane_posts,
        probe_posts=probe_posts,
    )
    return {"reviewed_scheduled_run_ids": sorted(ids), **asdict(profile)}


def read_floors(path: Path):
    with path.open(newline="") as file:
        return {
            row["source_health_key"]: int(row["workday_post_floor"])
            for row in csv.DictReader(file)
            if row["platform"] == "workday" and row["workday_identity_valid"] == "True"
            and row["workday_post_floor"]
        }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("receipts", type=Path)
    parser.add_argument("source_ledger", type=Path)
    parser.add_argument("--lane-posts", type=int, required=True)
    parser.add_argument("--probe-posts", type=int, required=True)
    parser.add_argument("--unknown-board-posts", type=int, required=True)
    args = parser.parse_args()
    try:
        proposed = prepare(
            json.loads(args.receipts.read_text()), read_floors(args.source_ledger),
            lane_posts=args.lane_posts, probe_posts=args.probe_posts,
            unknown_board_posts=args.unknown_board_posts,
        )
    except (KeyError, OSError, TypeError, ValueError) as exc:
        parser.exit(2, f"{exc}\n")
    print(json.dumps(proposed, indent=2, sort_keys=True))


if __name__ == "__main__":
    main()
