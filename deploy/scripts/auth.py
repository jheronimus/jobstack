#!/usr/bin/env python3
"""One-off interactive Telegram authorization for jobstack (code-based fallback).

This is the code-based login path; `just auth` now uses the QR flow
(deploy/scripts/qr_auth.py). Run this helper manually only when you prefer
entering a login code (and 2FA password) over scanning a QR. It:
  1. Authorizes the Telethon user session used for channel retrieval.
  2. Verifies the aiogram bot token used for digest delivery and sends a
     test message to the designated "me" user when one exists.

The script blocks on input() for the login code (and 2FA password when
enabled), so it must run with an attached terminal:
  docker run --rm -it --entrypoint python <image> deploy/scripts/auth.py

Credentials come from the environment file the service already uses:
  TELEGRAM_API_ID / TG_API_ID, TELEGRAM_API_HASH / TG_API_HASH,
  TELEGRAM_BOT_TOKEN. The phone number may be prefilled via DEPLOY_TG_PHONE.
"""

from __future__ import annotations

import asyncio
import os
import sys

api_id = int(os.getenv("TELEGRAM_API_ID") or os.getenv("TG_API_ID") or "0")
api_hash = os.getenv("TELEGRAM_API_HASH") or os.getenv("TG_API_HASH") or ""
session_path = os.getenv("TELEGRAM_SESSION_PATH", "/etc/jobstack/telegram.session")
phone = os.getenv("DEPLOY_TG_PHONE") or os.getenv("TG_PHONE") or None
bot_token = os.getenv("TELEGRAM_BOT_TOKEN", "")
data_dir = os.getenv("JOBSTACK_DATA_DIR", "/var/lib/jobstack")
db_path = os.getenv("DB_PATH") or os.path.join(data_dir, "jobstack.db")


async def auth_telethon() -> None:
    """Connect, and if needed perform the interactive login, the user client."""
    from telethon import TelegramClient

    client = TelegramClient(session_path, api_id, api_hash)
    try:
        await client.connect()
        if await client.is_user_authorized():
            me = await client.get_me()
            print(
                f"[telethon] session already authorized: "
                f"{me.first_name} (@{me.username}, id={me.id})"
            )
            return
        await client.start(phone=phone)
        me = await client.get_me()
        print(
            f"[telethon] session authorized: "
            f"{me.first_name} (@{me.username}, id={me.id})"
        )
    finally:
        await client.disconnect()


async def find_me_id() -> int | None:
    """Return the telegram_id of the designated 'me' user, if any."""
    import aiosqlite

    async with aiosqlite.connect(db_path) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT telegram_id FROM users WHERE is_me = 1 LIMIT 1"
        ) as cur:
            row = await cur.fetchone()
    return int(row["telegram_id"]) if row else None


async def verify_bot() -> None:
    """Verify the digest-delivery bot token and send a test message."""
    if not bot_token:
        print(
            "[bot] TELEGRAM_BOT_TOKEN is not set; "
            "digest delivery cannot be verified. Add it to .env."
        )
        return
    from aiogram import Bot

    bot = Bot(token=bot_token)
    try:
        me = await bot.get_me()
        print(f"[bot] token valid: @{me.username} (id={me.id})")
        recipient = await find_me_id()
        if recipient is None:
            print(
                "[bot] no 'me' user set yet; approve a user and mark them "
                "as *me* under Admin -> Users in the WebUI, then re-run "
                "just auth to send a test digest message."
            )
            return
        await bot.send_message(
            chat_id=recipient,
            text="✅ Jobstack auth check passed. Telegram channels are ready.",
        )
        print(f"[bot] test message sent to me user {recipient}")
    except Exception as exc:  # noqa: BLE001
        print(f"[bot] warning: digest delivery check failed: {exc}")
    finally:
        await bot.session.close()


async def main() -> None:
    if not api_id or not api_hash:
        print(
            "error: TG_API_ID / TG_API_HASH are not set in the host .env.",
            file=sys.stderr,
        )
        sys.exit(1)
    await auth_telethon()
    await verify_bot()
    print("Authorization complete. Restarting the service is handled by just auth.")


if __name__ == "__main__":
    asyncio.run(main())
