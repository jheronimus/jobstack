"""Per-user digest pipeline.

Loads pending ads, classifies them, repairs malformed entries, assembles the
message, and delivers it. The runner layer is only responsible for scheduling
and supplying dependencies.
"""

from __future__ import annotations

import logging
import sqlite3
from dataclasses import dataclass
from typing import TYPE_CHECKING, Any

if TYPE_CHECKING:
    from aiogram import Bot

from jobstack.bot.delivery import send_digest
from jobstack.digest.classify import filter_and_classify_ads
from jobstack.digest.validate import repair_ad, validate_ad
from jobstack.storage.ads import load_pending_ads
from jobstack.telegram.filter import filter_raw_telegram_posts
from jobstack.telegram.store import load_raw_post

if TYPE_CHECKING:
    from jobstack.agent.batch import ContextBudget

logger = logging.getLogger(__name__)


@dataclass(frozen=True)
class PipelineUser:
    """Minimal user identity needed by the digest pipeline."""

    telegram_id: int
    custom_prompt: str


@dataclass(frozen=True)
class PipelineResult:
    """Outcome of one digest pipeline run."""

    digest_text: str
    user_id: int
    ads_processed: int


async def run_digest_pipeline(
    user: PipelineUser,
    run_id: int,
    settings: dict[str, Any],
    bot: "Bot",
    conn: sqlite3.Connection,
    budget: "ContextBudget",
) -> PipelineResult:
    """Run the full per-user digest flow and return the delivered text."""
    ads = load_pending_ads(conn, run_id)
    classifications = await filter_and_classify_ads(
        ads,
        settings["openai_api_key"],
        settings["openai_endpoint"],
        settings["openai_model"],
        settings["classify_prompt"],
        custom_prompt=user.custom_prompt,
        run_id=run_id,
        attempt_conn=conn,
        budget=budget,
    )
    if ads and not classifications:
        raise RuntimeError("AI returned no classifications for pending ads.")

    ads = await _repair_digest_ads(ads, classifications, settings, run_id, conn, budget)
    repair_counts = {
        str(row[0]): int(row[1])
        for row in conn.execute(
            "SELECT action, COUNT(*) FROM ai_attempts "
            "WHERE run_id = ? AND stage = 'repair_validation' "
            "GROUP BY action",
            (run_id,),
        )
    }

    digest_text = await send_digest(bot, user.telegram_id, ads, classifications)
    section_counts = {
        fit: sum(1 for item in classifications if item.get("fit") == fit)
        for fit in ("strong", "moderate", "weak", "reject")
    }
    logger.info(
        "Digest pipeline summary run_id=%s pending=%s classified=%s "
        "sections=%s repaired=%s omitted_invalid=%s chars=%s",
        run_id,
        len(ads),
        len(classifications),
        section_counts,
        repair_counts.get("repair", 0),
        repair_counts.get("omit", 0),
        len(digest_text),
    )
    return PipelineResult(
        digest_text=digest_text, user_id=user.telegram_id, ads_processed=len(ads)
    )


async def _repair_digest_ads(
    ads: list[dict[str, Any]],
    classifications: list[dict[str, Any]],
    settings: dict[str, Any],
    run_id: int,
    conn: sqlite3.Connection,
    budget: "ContextBudget",
) -> list[dict[str, Any]]:
    """Repair accepted malformed Telegram ads once and omit terminal failures."""
    accepted = {
        str(item["fingerprint"])
        for item in classifications
        if item.get("fit") in {"strong", "moderate", "weak"}
    }
    result: list[dict[str, Any]] = []
    for ad in ads:
        repaired = await _try_repair_ad(ad, accepted, settings, run_id, conn, budget)
        result.append(repaired if repaired is not None else ad)
    return result


async def _try_repair_ad(
    ad: dict[str, Any],
    accepted: set[str],
    settings: dict[str, Any],
    run_id: int,
    conn: sqlite3.Connection,
    budget: "ContextBudget",
) -> dict[str, Any] | None:
    """Repair one accepted malformed Telegram ad, or return None to keep it."""
    fingerprint = str(ad["fingerprint"])
    errors = validate_ad(ad)
    if fingerprint not in accepted or not errors:
        return None

    source_fp = str(ad.get("source_fingerprint") or "")
    if ad.get("source") != "telegram" or not source_fp:
        _record_repair_result(conn, run_id, fingerprint, errors, False)
        return None

    raw = load_raw_post(conn, source_fp)
    if raw is None:
        _record_repair_result(conn, run_id, fingerprint, errors, False)
        return None

    repaired, fields = await repair_ad(
        ad,
        raw,
        lambda raw_post: _normalize_one_raw_post(
            raw_post, source_fp, settings, run_id, conn, budget
        ),
    )
    _record_repair_result(
        conn,
        run_id,
        fingerprint,
        fields or errors,
        repaired is not None,
    )
    return repaired


async def _normalize_one_raw_post(
    raw_post: dict[str, object],
    source_fp: str,
    settings: dict[str, Any],
    run_id: int,
    conn: sqlite3.Connection,
    budget: "ContextBudget",
) -> list[dict[str, Any]]:
    """Run the Telegram normalizer on a single raw post during repair."""
    payload = {**raw_post, "fingerprint": source_fp}
    return await filter_raw_telegram_posts(
        [payload],
        settings["openai_api_key"],
        settings["openai_endpoint"],
        settings["openai_model"],
        settings["filter_prompt"],
        run_id=run_id,
        attempt_conn=conn,
        budget=budget,
        stage="repair",
    )


def _record_repair_result(
    conn: sqlite3.Connection,
    run_id: int,
    fingerprint: str,
    fields: list[str],
    success: bool,
) -> None:
    """Log a repair or omit decision for one ad."""
    from jobstack.agent.attempts import AttemptEvent, record_attempt

    record_attempt(
        conn,
        AttemptEvent(
            run_id=run_id,
            stage="repair_validation",
            batch_id=f"repair-{fingerprint}",
            attempt=1,
            fingerprints=[fingerprint],
            item_count=1,
            input_tokens=0,
            reserved_output_tokens=0,
            duration_ms=0,
            reason="malformed_fields",
            action="repair" if success else "omit",
            outcome="success" if success else "failed",
            repaired_fields=fields if success else [],
        ),
    )
