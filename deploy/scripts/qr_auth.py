#!/usr/bin/env python3
"""Authorize the jobstack Telegram user session via QR login, in-container.

Run inside a throwaway container on the deploy host (via `just auth`) so no
session file is ever created on the laptop:

  docker run --rm -it --entrypoint python <image> deploy/scripts/qr_auth.py

The script connects with the credentials the host .env already provides
(TG_API_ID / TG_API_HASH), prints a QR code to stdout, and waits for it to
be scanned with the Telegram app on the phone (on the account used for
channel retrieval). The authorized session is written straight to
TELEGRAM_SESSION_PATH (the mounted host config dir), and the running
service picks it up on restart. No login codes are involved.
"""

from __future__ import annotations

import asyncio
import os

import qrcode
from telethon import TelegramClient

SESSION = os.getenv("TELEGRAM_SESSION_PATH", "/etc/jobstack/telegram.session")
API_ID = int(os.getenv("TG_API_ID") or os.getenv("TELEGRAM_API_ID") or "0")
API_HASH = os.getenv("TG_API_HASH") or os.getenv("TELEGRAM_API_HASH") or ""
QR_TIMEOUT = int(os.getenv("TG_QR_TIMEOUT", "180"))
TOKEN_WAIT = 20


def show_qr(url: str) -> None:
    qr = qrcode.QRCode(border=1)
    qr.add_data(url)
    qr.make(fit=True)
    print("\n=== Scan with the Telegram app on the phone (correct account active) ===")
    qr.print_ascii(invert=True)
    print("Fallback URL:", url)


async def main() -> None:
    if not API_ID or not API_HASH:
        raise SystemExit(
            "TG_API_ID and TG_API_HASH are required (set them in the host .env)."
        )
    client = TelegramClient(SESSION, API_ID, API_HASH)
    await client.connect()
    if await client.is_user_authorized():
        me = await client.get_me()
        print(f"Already authorized: {me.first_name} (@{me.username}, id={me.id})")
        await client.disconnect()
        return
    start = asyncio.get_event_loop().time()
    while asyncio.get_event_loop().time() - start < QR_TIMEOUT:
        qr = await client.qr_login()
        show_qr(qr.url)
        try:
            await qr.wait(timeout=TOKEN_WAIT)
            break
        except asyncio.TimeoutError:
            print("\n[token expired; showing a fresh QR]")
    me = await client.get_me()
    if me is None:
        raise SystemExit("QR login did not complete in time.")
    print(f"Authorized: {me.first_name} (@{me.username}, id={me.id})")
    print(f"Session written to {SESSION}")
    await client.disconnect()


if __name__ == "__main__":
    asyncio.run(main())
