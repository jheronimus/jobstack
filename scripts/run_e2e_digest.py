"""Run the Telegram collection and digest delivery pipeline e2e."""

from __future__ import annotations

import asyncio

import aiosqlite
from aiogram import Bot

from jobstack.bot.delivery import send_digest
from jobstack.digest.classify import filter_and_classify_ads
from jobstack.settings import DB_PATH, TELEGRAM_BOT_TOKEN
from jobstack.storage.db import get_connection
from jobstack.telegram.fetch import fetch_jobs
from jobstack.telegram.store import save_normalized_ads, save_raw_posts


async def main() -> None:
    print("Starting end-to-end digest run...")

    # 1. Fetch me user and global settings
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT * FROM users WHERE is_me = 1 AND status = 'approved';"
        ) as cursor:
            me_user = await cursor.fetchone()
        async with db.execute("SELECT * FROM global_settings WHERE id = 1;") as cursor:
            gs = await cursor.fetchone()
        if not me_user:
            print("Error: No approved 'me' user found in database.")
            return
        if not gs:
            print("Error: Global settings not found in database.")
            return

        telegram_id = me_user["telegram_id"]
        # Fetch user filter prompt
        async with db.execute(
            "SELECT custom_prompt FROM user_prefs WHERE telegram_id = ?;",
            (telegram_id,),
        ) as cursor:
            pref_row = await cursor.fetchone()
            custom_prompt = pref_row["custom_prompt"] if pref_row else ""

    print(f"Me User: {me_user['telegram_name']} ({telegram_id})")
    print(f"API Key present: {bool(gs['openai_api_key'])}")

    # 2. Telegram Collection from 20 channels
    from jobstack.settings import (
        TELEGRAM_API_HASH,
        TELEGRAM_API_ID,
        TELEGRAM_SESSION_PATH,
    )

    print("Fetching jobs from 20 channels in HR folder...")
    jobs = await fetch_jobs(
        session_path=TELEGRAM_SESSION_PATH,
        api_id=TELEGRAM_API_ID,
        api_hash=TELEGRAM_API_HASH,
        folder_name="HR",
        limit_per_channel=5,
        limit_channels=20,
    )
    print(f"Fetched {len(jobs)} posts from Telegram.")

    if not jobs:
        print("No jobs collected, exiting.")
        return

    # 3. Store to DB
    print("Storing raw posts and normalizing ads...")
    conn = get_connection(DB_PATH)
    try:
        save_raw_posts(conn, jobs)
        save_normalized_ads(conn, jobs)
    finally:
        conn.close()
    print("Ads successfully stored.")

    # 4. Run Classification
    print("Running classification on ads...")
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute("SELECT * FROM ads;") as cursor:
            ads_rows = await cursor.fetchall()
            ads = [dict(r) for r in ads_rows]

    system_prompt = f"{gs['classify_prompt']}\n\n{custom_prompt}".strip()
    conn = get_connection(DB_PATH)
    try:
        classifications = await filter_and_classify_ads(
            conn,
            gs["openai_api_key"],
            gs["openai_endpoint"],
            gs["openai_model"],
            system_prompt,
        )
    except Exception as exc:
        print(f"Classification failed, falling back to all ads as fallback: {exc}")
        classifications = [
            {"fingerprint": ad["fingerprint"], "fit": "fallback"} for ad in ads
        ]
    finally:
        conn.close()
    print(f"Classified {len(classifications)} ads.")

    # 5. Deliver Digest
    if not TELEGRAM_BOT_TOKEN:
        print("Error: TELEGRAM_BOT_TOKEN not configured, cannot send digest.")
        return

    print("Delivering digest to Telegram...")
    bot = Bot(token=TELEGRAM_BOT_TOKEN)
    try:
        await send_digest(bot, telegram_id, ads, classifications)
        print("Digest successfully delivered!")
    finally:
        await bot.session.close()


if __name__ == "__main__":
    asyncio.run(main())
