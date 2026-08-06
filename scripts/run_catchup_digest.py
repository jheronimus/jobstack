"""Deliver this week's digest entries that the delivered digests missed.

Re-classifies the pending ad pools for the given pipeline runs with the current
pipeline and active AI profile, renders accepted entries with the current
formatter, and sends the entries absent from the delivered digests to the
operator via Telegram.

Usage:
  JOBSTACK_DATA_DIR=/var/lib/jobstack TELEGRAM_BOT_TOKEN=... TELEGRAM_RECIPIENT=... \\
    uv run python scripts/run_catchup_digest.py --run-ids 50 51 52 53
"""

from __future__ import annotations

import argparse
import asyncio
import html
import logging
import os
import sqlite3
from typing import Any

from aiogram import Bot

from jobstack.agent.batch import ContextBudget
from jobstack.digest.classify import filter_and_classify_ads
from jobstack.digest.create import _SECTIONS, _format_entry
from jobstack.digest.validate import validate_ad, validate_digest
from jobstack.server.dashboard import get_ai_credentials, get_settings
from jobstack.settings import (
    DB_PATH,
    LLM_CONTEXT_SAFETY_RATIO,
    LLM_CONTEXT_TOKENS,
    LLM_MAX_OUTPUT_TOKENS,
)
from jobstack.storage.ads import load_pending_ads
from jobstack.storage.db import get_connection

logging.basicConfig(level=logging.INFO, format="%(levelname)s %(name)s %(message)s")
logger = logging.getLogger("catchup")

MAX_CHARS = 4096
_FIT_RANK = {"strong": 0, "moderate": 1, "weak": 2}


def _budget() -> ContextBudget:
    return ContextBudget(
        LLM_CONTEXT_TOKENS, LLM_CONTEXT_SAFETY_RATIO, LLM_MAX_OUTPUT_TOKENS
    )


def _delivered_text(conn: sqlite3.Connection, run: dict[str, Any]) -> str:
    """Return the digest text delivered right after the run started."""
    row = conn.execute(
        "SELECT digest_text FROM digests WHERE telegram_id = ? "
        "AND created_at >= ? ORDER BY created_at LIMIT 1;",
        (run["user_id"], run["started_at"]),
    ).fetchone()
    return str(row[0]) if row else ""


def _headline(ad: dict[str, Any]) -> str:
    """Render the headline exactly as the delivered digest did."""
    title = html.escape(str(ad["title"]))
    employer = html.escape(str(ad["employer"]))
    return f"<b>{title}</b> in <i>{employer}</i>"


def _missed_entries(
    ads: list[dict[str, Any]],
    classifications: list[dict[str, Any]],
    delivered: str,
) -> list[tuple[dict[str, Any], dict[str, Any]]]:
    """Return accepted, renderable entries whose headline was not delivered."""
    ad_map = {str(ad["fingerprint"]): ad for ad in ads}
    missed: list[tuple[dict[str, Any], dict[str, Any]]] = []
    for item in classifications:
        if item.get("fit") not in _FIT_RANK:
            continue
        ad = ad_map.get(str(item.get("fingerprint")))
        if ad is None or validate_ad(ad):
            continue
        if _headline(ad) not in delivered:
            missed.append((ad, item))
    return missed


def _pack_messages(
    title: str, missed: list[tuple[dict[str, Any], dict[str, Any]]]
) -> list[str]:
    """Greedily pack section headers and entries into bounded messages."""
    missed.sort(key=_entry_rank)
    blocks = _build_blocks(title, missed)

    messages: list[str] = []
    current: list[str] = []
    for block in blocks:
        if current and len("\n\n".join([*current, block])) > MAX_CHARS:
            messages.append("\n\n".join(current))
            current = [block]
        else:
            current.append(block)
    if current:
        messages.append("\n\n".join(current))
    for message in messages:
        validate_digest(message)
    return messages


def _entry_rank(pair: tuple[dict[str, Any], dict[str, Any]]) -> tuple[int, int]:
    fit = str(pair[1].get("fit"))
    score = int(pair[1].get("score") or 0)
    return (_FIT_RANK.get(fit, 3), -score)


def _build_blocks(
    title: str, missed: list[tuple[dict[str, Any], dict[str, Any]]]
) -> list[str]:
    """Return section headers and rendered entries as packable blocks."""
    sections: dict[str, list[str]] = {fit: [] for fit, _ in _SECTIONS}
    for ad, item in missed:
        sections[str(item.get("fit"))].append(_format_entry(ad, item))

    blocks: list[str] = [f"<b>📋 {title}</b>"]
    for fit, name in _SECTIONS:
        entries = sections[fit]
        if not entries:
            continue
        blocks.append(f"<b>🔥 {name}</b>")
        blocks.extend(entries)
    return blocks


async def _process_run(
    conn: sqlite3.Connection,
    bot: Bot | None,
    recipient: int,
    run_id: int,
    api_key: str,
    endpoint: str,
    model: str,
    classify_prompt: str,
    dry_run: bool,
) -> int:
    """Classify one run's pool and deliver its missed entries; return messages sent."""
    row = conn.execute(
        "SELECT id, user_id, started_at FROM pipeline_runs WHERE id = ?",
        (run_id,),
    ).fetchone()
    if row is None:
        logger.warning("Run %s not found, skipping", run_id)
        return 0
    run = dict(row)
    ads = load_pending_ads(conn, run_id)
    classifications = await filter_and_classify_ads(
        ads,
        api_key,
        endpoint,
        model,
        classify_prompt,
        run_id=run_id,
        attempt_conn=conn,
        budget=_budget(),
    )
    delivered = _delivered_text(conn, run)
    missed = _missed_entries(ads, classifications, delivered)
    date_label = (run["started_at"] or "")[:10]
    sent = 0
    for message in _pack_messages(f"Пропущенное {date_label}", missed):
        if dry_run:
            logger.info("DRY RUN run %s: %s chars", run_id, len(message))
            continue
        if bot is None:
            raise RuntimeError("Bot not available for delivery.")
        await bot.send_message(
            chat_id=recipient,
            text=message,
            parse_mode="HTML",
            disable_web_page_preview=True,
        )
        sent += 1
        logger.info("Delivered catch-up message for run %s", run_id)
    logger.info(
        "Run %s: pending=%s accepted=%s missed=%s",
        run_id,
        len(ads),
        len(classifications),
        len(missed),
    )
    return sent


async def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--run-ids", nargs="+", type=int, required=True)
    parser.add_argument(
        "--dry-run", action="store_true", help="Print messages instead of sending."
    )
    args = parser.parse_args()

    settings = await get_settings(DB_PATH)
    creds = await get_ai_credentials(DB_PATH)
    classify_prompt = settings.get("classify_prompt", "")
    api_key = creds.get("openai_api_key", "")
    endpoint = creds.get("openai_endpoint", "")
    model = creds.get("openai_model", "")
    if not api_key or not classify_prompt:
        raise RuntimeError("Missing classify credentials or prompt.")

    bot_token = os.getenv("TELEGRAM_BOT_TOKEN", "")
    recipient_raw = os.getenv("TELEGRAM_RECIPIENT", "")
    if not args.dry_run and (not bot_token or not recipient_raw):
        raise RuntimeError("TELEGRAM_BOT_TOKEN and TELEGRAM_RECIPIENT are required.")
    recipient = int(recipient_raw) if recipient_raw else 0

    conn = get_connection(DB_PATH)
    bot = Bot(token=bot_token) if not args.dry_run else None
    sent_count = 0
    try:
        for run_id in args.run_ids:
            sent_count += await _process_run(
                conn,
                bot,
                recipient,
                run_id,
                api_key,
                endpoint,
                model,
                classify_prompt,
                args.dry_run,
            )
    finally:
        if bot is not None:
            await bot.session.close()
        conn.close()
    print(f"\n✅ Sent {sent_count} catch-up message(s).")


if __name__ == "__main__":
    asyncio.run(main())
