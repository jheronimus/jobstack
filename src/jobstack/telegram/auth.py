"""Telegram client initialization and authentication helper.

Exposes connect_client helper which configures, connects, and verifies
user authorization of a Telethon TelegramClient.
"""

from __future__ import annotations

from pathlib import Path

from telethon import TelegramClient


async def connect_client(
    session_path: str | Path,
    api_id: int,
    api_hash: str,
) -> TelegramClient:
    """
    Initialize, connect, and verify authorization of a TelegramClient.

    Params:
        session_path: Path to the session file.
        api_id: Telegram API ID.
        api_hash: Telegram API hash.

    Returns:
        Connected and authorized TelegramClient.
    """
    client = TelegramClient(str(session_path), api_id, api_hash)
    await client.connect()
    try:
        if not await client.is_user_authorized():
            await client.disconnect()
            raise RuntimeError("Telegram client is not authorized.")
        return client
    except Exception:
        await client.disconnect()
        raise
