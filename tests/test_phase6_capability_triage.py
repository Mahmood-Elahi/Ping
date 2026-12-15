from __future__ import annotations

from datetime import datetime, timezone

import pytest

from src.scraper.company_careers.adapters import greenhouse, smartrecruiters
from src.scraper.company_careers.incremental import (
    CrawlMode,
    IncrementalCapability,
    IncrementalCheckpoint,
    choose_crawl_mode,
)
NOW = datetime(2026, 10, 10, tzinfo=timezone.utc)


@pytest.mark.parametrize("adapter", [greenhouse, smartrecruiters])
def test_full_crawl_only_family_cannot_initialize_incremental_checkpoint(adapter):
    policy = adapter.INCREMENTAL_POLICY
    assert policy.capability is IncrementalCapability.NONE
    checkpoint = IncrementalCheckpoint(
        source_scope_key="example::default",
        provider_identity=f"{adapter.__name__}:example",
        config_fingerprint="a" * 64,
        strategy_version=policy.strategy_version,
        timestamp_watermark=NOW,
        last_successful_full_at=NOW,
        updated_at=NOW,
    )

    decision = choose_crawl_mode(
        source_scope_key_value="example::default",
        provider_identity=f"{adapter.__name__}:example",
        config_fingerprint="a" * 64,
        policy=policy,
        checkpoint=checkpoint,
        now=NOW,
    )

    assert decision.mode is CrawlMode.FULL_AUTHORITATIVE
    assert decision.reason == "capability_none"
    assert not decision.checkpoint_valid
