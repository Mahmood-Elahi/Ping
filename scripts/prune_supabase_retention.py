#!/usr/bin/env python3
"""Read the reviewable Supabase retention plan."""

from __future__ import annotations

import argparse
import json
import sys
from datetime import datetime, timezone
from pathlib import Path


REPOSITORY_ROOT = Path(__file__).resolve().parents[1]
if str(REPOSITORY_ROOT) not in sys.path:
    sys.path.insert(0, str(REPOSITORY_ROOT))

from src.integrations.supabase_job_store import (
    DEFAULT_RETENTION_BATCH_SIZE,
    SupabaseJobStore,
)
from src.scraper.company_careers.freshness import (
    DEFAULT_FRESHNESS_CONFIG_PATH,
    load_freshness_config,
    parse_reference_time,
)



def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        description="Read a plan for bounded Ping retention maintenance.",
        formatter_class=argparse.ArgumentDefaultsHelpFormatter,
    )
    parser.add_argument(
        "--freshness-config",
        default=DEFAULT_FRESHNESS_CONFIG_PATH,
        help="YAML containing the central retention policy",
    )
    parser.add_argument(
        "--as-of",
        type=parse_reference_time,
        help="Deterministic ISO-8601 retention reference time",
    )
    parser.add_argument(
        "--batch-size",
        type=int,
        default=DEFAULT_RETENTION_BATCH_SIZE,
        help="Maximum jobs and ownership rows per job category, and history rows per table",
    )
    args = parser.parse_args(argv)
    if not 1 <= args.batch_size <= 5000:
        parser.error("--batch-size must be between 1 and 5000")
    return args


def run(args: argparse.Namespace) -> int:
    config = load_freshness_config(args.freshness_config)
    as_of = args.as_of or datetime.now(timezone.utc)
    store = SupabaseJobStore.from_env(
        now_factory=lambda: as_of,
        retention_policy=config.retention,
    )
    store.validate_setup()

    report = store.maintain_retention(as_of=as_of, batch_size=args.batch_size)
    if report.get("review_protocol") != "admin-reviewed-plan-v1":
        raise RuntimeError("Install the guarded retention migration before reviewing a plan")
    print(json.dumps(report, indent=2, sort_keys=True))
    return 0


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    try:
        return run(args)
    except Exception as exc:
        print(
            f"[ERROR] Retention maintenance failed: {exc.__class__.__name__}: {exc}",
            file=sys.stderr,
        )
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
