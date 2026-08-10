"""End-to-end digest test — classify 20 recent real ads and deliver via Telegram.

Reads API credentials from global_settings DB table (same as the web UI).
Selects the 20 most recent ads, runs classification, assembles the digest,
and delivers it to the designated me user via Telegram bot.

Usage:
  JOBSTACK_DATA_DIR=/home/user/.local/share/jobstack \
  TELEGRAM_BOT_TOKEN=... \
  TELEGRAM_ME_ID=<your telegram id> \
  uv run python scripts/run_e2e_digest.py
"""

from __future__ import annotations

import asyncio
import logging
import os
from datetime import datetime, timezone

import aiosqlite
from aiogram import Bot

from jobstack.agent.batch import ContextBudget
from jobstack.digest.classify import filter_and_classify_ads
from jobstack.digest.create import assemble_digest
from jobstack.digest.validate import validate_digest
from jobstack.settings import (
    DB_PATH,
    LLM_CONTEXT_SAFETY_RATIO,
    LLM_CONTEXT_TOKENS,
    LLM_MAX_OUTPUT_TOKENS,
)
from jobstack.storage.db import get_connection, run_migrations

logging.basicConfig(level=logging.INFO, format="%(levelname)s %(name)s %(message)s")
logger = logging.getLogger("e2e")

AD_LIMIT = 20


def _budget() -> ContextBudget:
    return ContextBudget(
        LLM_CONTEXT_TOKENS, LLM_CONTEXT_SAFETY_RATIO, LLM_MAX_OUTPUT_TOKENS
    )


async def main() -> None:
    bot_token = os.getenv("TELEGRAM_BOT_TOKEN", "")
    target = os.getenv("TELEGRAM_ME_ID", "")
    if not bot_token or not target:
        raise RuntimeError("TELEGRAM_BOT_TOKEN and TELEGRAM_ME_ID are required.")
    telegram_id = int(target)

    # ── Resolve credentials from DB ─────────────────────────────────────
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        cur = await db.execute(
            "SELECT openai_api_key, openai_endpoint, openai_model, "
            "filter_prompt, classify_prompt FROM global_settings WHERE id = 1"
        )
        gs = await cur.fetchone()
    if gs is None:
        raise RuntimeError("global_settings row missing.")
    api_key = gs["openai_api_key"]
    endpoint = gs["openai_endpoint"]
    model = gs["openai_model"]
    classify_prompt = gs["classify_prompt"]
    if not api_key:
        raise RuntimeError("API key empty — configure via Admin WebUI.")

    # ── Select 20 most recent ads ───────────────────────────────────────
    conn = get_connection(DB_PATH)
    run_migrations(conn)
    ads = [
        dict(row)
        for row in conn.execute(
            "SELECT * FROM ads WHERE employer IS NOT NULL "
            "ORDER BY added_at DESC LIMIT ?",
            (AD_LIMIT,),
        ).fetchall()
    ]
    logger.info("Selected %d most recent ads", len(ads))

    # ── Insert pipeline run row for tracking ────────────────────────────
    now = datetime.now(timezone.utc)
    conn.execute(
        "INSERT INTO pipeline_runs (user_id, started_at, status) "
        "VALUES (?, ?, 'running')",
        (telegram_id, now.isoformat()),
    )
    run_id = conn.execute("SELECT last_insert_rowid()").fetchone()[0]
    conn.commit()

    # ── Classify ────────────────────────────────────────────────────────
    logger.info("Running classification on %d ads…", len(ads))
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
    logger.info("Classification complete: %d results", len(classifications))

    # ── Assemble digest ─────────────────────────────────────────────────
    message, omitted = assemble_digest(ads, classifications)
    validate_digest(message)
    logger.info("Digest: %d chars, %d omitted for size", len(message), len(omitted))

    # ── Deliver via Telegram ────────────────────────────────────────────
    bot = Bot(token=bot_token)
    await bot.send_message(
        chat_id=telegram_id,
        text=message,
        parse_mode="HTML",
        disable_web_page_preview=True,
    )
    logger.info("Sent to Telegram ID %d", telegram_id)
    await bot.session.close()

    # ── Persist ─────────────────────────────────────────────────────────
    conn.execute(
        "INSERT INTO digests (telegram_id, created_at, digest_text) VALUES (?, ?, ?)",
        (telegram_id, now.isoformat(), message),
    )
    conn.execute(
        "UPDATE pipeline_runs SET completed_at = ?, status = 'success', "
        "ads_processed = ? WHERE id = ?",
        (datetime.now(timezone.utc).isoformat(), len(ads), run_id),
    )
    conn.commit()
    conn.close()

    # ── Stats ───────────────────────────────────────────────────────────
    counts = {
        fit: sum(1 for c in classifications if c.get("fit") == fit)
        for fit in ("strong", "moderate", "weak", "reject")
    }
    logger.info("Sections: %s", counts)
    print(f"\n✅ Digest delivered. {counts}")


if __name__ == "__main__":
    asyncio.run(main())
