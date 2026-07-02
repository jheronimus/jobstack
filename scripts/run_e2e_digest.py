"""Compile a ~20-ad digest preview from Telegram and optionally send it once."""

from __future__ import annotations

import argparse
import asyncio
import os
import sqlite3
import time
from datetime import datetime, timedelta, timezone
from typing import Any

from aiogram import Bot

from jobstack.agent.batch import ContextBudget
from jobstack.bot.delivery import send_digest
from jobstack.digest.classify import filter_and_classify_ads
from jobstack.digest.create import assemble_digest
from jobstack.digest.validate import validate_digest
from jobstack.server.runners import _repair_digest_ads
from jobstack.settings import (
    DB_PATH,
    LLM_CONTEXT_SAFETY_RATIO,
    LLM_CONTEXT_TOKENS,
    LLM_MAX_OUTPUT_TOKENS,
    TELEGRAM_API_HASH,
    TELEGRAM_API_ID,
    TELEGRAM_BOT_TOKEN,
    TELEGRAM_SESSION_PATH,
)
from jobstack.storage.db import get_connection, run_migrations
from jobstack.telegram.fetch import fetch_jobs
from jobstack.telegram.filter import filter_raw_telegram_posts
from jobstack.telegram.store import save_normalized_ads, save_raw_posts

MAX_ADS = int(os.getenv("E2E_MAX_ADS", "20"))
LOOKBACK_HOURS = int(os.getenv("E2E_LOOKBACK_HOURS", "12"))


def _load_configuration(conn: sqlite3.Connection) -> tuple[dict[str, Any], int, str]:
    settings_row = conn.execute("SELECT * FROM global_settings WHERE id = 1").fetchone()
    user_row = conn.execute(
        """
        SELECT u.telegram_id, COALESCE(p.custom_prompt, '') AS custom_prompt
        FROM users u LEFT JOIN user_prefs p ON p.telegram_id = u.telegram_id
        WHERE u.is_me = 1 AND u.status = 'approved'
        """
    ).fetchone()
    if settings_row is None or user_row is None:
        raise RuntimeError("Global settings and an approved 'me' user are required.")
    return dict(settings_row), int(user_row[0]), str(user_row[1])


async def compile_preview(send: bool) -> None:
    """Collect, normalize, classify, repair, and render one isolated preview."""
    run_id = -int(time.time())
    conn = get_connection(DB_PATH)
    run_migrations(conn)
    settings, telegram_id, custom_prompt = _load_configuration(conn)
    budget = ContextBudget(
        LLM_CONTEXT_TOKENS,
        LLM_CONTEXT_SAFETY_RATIO,
        LLM_MAX_OUTPUT_TOKENS,
    )
    try:
        since = datetime.now(timezone.utc) - timedelta(hours=LOOKBACK_HOURS)
        result = await fetch_jobs(
            session_path=TELEGRAM_SESSION_PATH,
            api_id=TELEGRAM_API_ID,
            api_hash=TELEGRAM_API_HASH,
            checkpoints={},
            bootstrap_since=since,
            folder_name="HR",
        )
        posts = sorted(
            result.posts,
            key=lambda post: post.get("published_at") or "",
            reverse=True,
        )[:MAX_ADS]
        if not posts:
            print("No Telegram posts found in the lookback window.")
            return

        save_raw_posts(conn, posts)
        normalized = await filter_raw_telegram_posts(
            posts,
            settings["openai_api_key"],
            settings["openai_endpoint"],
            settings["openai_model"],
            settings["filter_prompt"],
            run_id=run_id,
            attempt_conn=conn,
            budget=budget,
        )
        save_normalized_ads(conn, normalized)
        classifications = await filter_and_classify_ads(
            normalized,
            settings["openai_api_key"],
            settings["openai_endpoint"],
            settings["openai_model"],
            settings["classify_prompt"],
            run_id=run_id,
            attempt_conn=conn,
            custom_prompt=custom_prompt,
            budget=budget,
        )
        if normalized and not classifications:
            raise RuntimeError("AI returned no classifications for normalized ads.")
        repaired = await _repair_digest_ads(
            normalized, classifications, settings, run_id, conn
        )
        message, omitted = assemble_digest(repaired, classifications)
        validate_digest(message)
        attempts = conn.execute(
            "SELECT COUNT(*) FROM ai_attempts WHERE run_id = ?", (run_id,)
        ).fetchone()[0]
        print(
            f"posts={len(posts)} normalized={len(normalized)} "
            f"classified={len(classifications)} omitted={len(omitted)} "
            f"ai_attempts={attempts} chars={len(message)}"
        )
        print(message)
        if send:
            if not TELEGRAM_BOT_TOKEN:
                raise RuntimeError("TELEGRAM_BOT_TOKEN is not configured.")
            bot = Bot(token=TELEGRAM_BOT_TOKEN)
            try:
                delivered = await send_digest(
                    bot, telegram_id, repaired, classifications
                )
            finally:
                await bot.session.close()
            conn.execute(
                "INSERT INTO digests (telegram_id, created_at, digest_text) "
                "VALUES (?, ?, ?)",
                (telegram_id, datetime.now(timezone.utc).isoformat(), delivered),
            )
            conn.commit()
            print("sent=1")
    finally:
        conn.close()


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--send", action="store_true")
    args = parser.parse_args()
    asyncio.run(compile_preview(send=args.send))


if __name__ == "__main__":
    main()
