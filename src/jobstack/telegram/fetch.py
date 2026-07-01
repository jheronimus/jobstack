"""Fetch job postings from Telegram channels in a specific folder.

Fetches messages from dialogs contained in a designated Telegram folder using
Telethon, formats them, and persists the raw items to a temporary JSON file.
"""

from __future__ import annotations

import asyncio
import json
import logging
from pathlib import Path
from typing import Any

from telethon import TelegramClient
from telethon.errors import FloodWaitError
from telethon.tl.functions.messages import GetDialogFiltersRequest

from jobstack.telegram.auth import connect_client

logger = logging.getLogger(__name__)

DEFAULT_OUTPUT_PATH = "/tmp/jobstack_telegram_jobs.json"


async def fetch_jobs(
    session_path: str | Path,
    api_id: int,
    api_hash: str,
    folder_name: str = "HR",
    limit_per_channel: int = 100,
    output_path: str | Path = DEFAULT_OUTPUT_PATH,
    delay_seconds: float = 0.5,
    limit_channels: int | None = None,
) -> list[dict[str, Any]]:
    """
    Fetch jobs from channels in the specified folder and save to a temporary file.

    Params:
        session_path: Path to the Telethon session file.
        api_id: Telegram API ID.
        api_hash: Telegram API hash.
        folder_name: Name of the Telegram folder to fetch from.
        limit_per_channel: Max messages to retrieve per channel.
        output_path: File path to save the JSON output.
        delay_seconds: Delay in seconds between reading different channels.
        limit_channels: Maximum number of channels to fetch from (for testing).

    Returns:
        List of fetched job message dictionaries.
    """
    client = await connect_client(session_path, api_id, api_hash)
    try:
        peer_ids = await _resolve_folder_peers(client, folder_name)
        jobs = await _fetch_all_channels(
            client,
            peer_ids,
            limit_per_channel,
            delay_seconds,
            folder_name,
            limit_channels,
        )
        _save_jobs_to_file(jobs, output_path)
        return jobs
    finally:
        await client.disconnect()


async def _resolve_folder_peers(client: TelegramClient, folder_name: str) -> set[int]:
    """
    Resolve the peer IDs of channels inside a given Telegram folder.

    Params:
        client: The authorized Telethon client.
        folder_name: The target folder name.

    Returns:
        Set of integer peer IDs.
    """
    result = await client(GetDialogFiltersRequest())
    filters = getattr(result, "filters", result) or []
    for filt in filters:
        title = getattr(filt, "title", None)
        title_text = (
            getattr(title, "text", title) if not isinstance(title, str) else title
        )
        if title_text and title_text.upper() == folder_name.upper():
            return _extract_peer_ids(filt)
    raise ValueError(f"Telegram folder '{folder_name}' not found.")


def _extract_peer_ids(filt: Any) -> set[int]:
    """
    Extract channel peer IDs from a dialog filter.

    Params:
        filt: The DialogFilter object.

    Returns:
        Set of integer peer IDs.
    """
    peer_ids = set()
    for p in getattr(filt, "include_peers", []):
        pid = _input_peer_id(p)
        if pid is not None:
            peer_ids.add(pid)
    return peer_ids


def _input_peer_id(peer: Any) -> int | None:
    """
    Extract a numeric ID from an InputPeer object.

    Params:
        peer: The InputPeer object.

    Returns:
        Integer ID or None if not found.
    """
    for attr in ("channel_id", "chat_id", "user_id"):
        val = getattr(peer, attr, None)
        if val is not None:
            return int(val)
    return None


async def _fetch_all_channels(
    client: TelegramClient,
    peer_ids: set[int],
    limit: int,
    delay: float,
    folder_name: str,
    limit_channels: int | None,
) -> list[dict[str, Any]]:
    """
    Iterate dialogs, match folder peer IDs, and fetch messages from each.

    Params:
        client: The authorized Telethon client.
        peer_ids: Set of folder peer IDs.
        limit: Max messages to retrieve per channel.
        delay: Delay between channel fetches.
        folder_name: Folder name.
        limit_channels: Maximum number of channels to fetch from.

    Returns:
        List of formatted job postings.
    """
    jobs: list[dict[str, Any]] = []
    fetched_channels = 0
    async for dialog in client.iter_dialogs():
        if limit_channels is not None and fetched_channels >= limit_channels:
            break
        peer_id = getattr(dialog.entity, "id", None)
        if peer_id not in peer_ids:
            continue
        channel_jobs = await _fetch_channel_messages(client, dialog, limit, folder_name)
        jobs.extend(channel_jobs)
        fetched_channels += 1
        await asyncio.sleep(delay)
    return jobs


async def _fetch_channel_messages(
    client: TelegramClient,
    dialog: Any,
    limit: int,
    folder_name: str,
) -> list[dict[str, Any]]:
    """
    Fetch and format messages from a single dialog.

    Params:
        client: The Telethon client.
        dialog: The Dialog object.
        limit: Max messages to fetch.
        folder_name: Folder name.

    Returns:
        List of formatted message dictionaries.
    """
    try:
        return await _get_messages(client, dialog, limit, folder_name)
    except FloodWaitError as exc:
        logger.warning("Flood wait hit: sleeping %d seconds", exc.seconds)
        await asyncio.sleep(exc.seconds)
        return []


async def _get_messages(
    client: TelegramClient,
    dialog: Any,
    limit: int,
    folder_name: str,
) -> list[dict[str, Any]]:
    """
    Get messages from standard client history.

    Params:
        client: The Telethon client.
        dialog: The Dialog object.
        limit: Max messages to fetch.
        folder_name: Folder name.

    Returns:
        List of formatted message dicts.
    """
    channel_jobs = []
    async for message in client.iter_messages(dialog, limit=limit):
        if message.text and message.text.strip():
            channel_jobs.append(_format_message(dialog, message, folder_name))
    return channel_jobs


def _format_message(dialog: Any, message: Any, folder_name: str) -> dict[str, Any]:
    """
    Format a Telegram message into a standard dictionary.

    Params:
        dialog: The Dialog object.
        message: The Message object.
        folder_name: Folder name.

    Returns:
        Formatted job dictionary.
    """
    username = getattr(dialog.entity, "username", None)
    url = f"https://t.me/{username}/{message.id}" if username else None
    return {
        "channel_id": dialog.entity.id,
        "channel_title": dialog.name,
        "channel_username": username,
        "message_id": message.id,
        "published_at": message.date.isoformat() if message.date else None,
        "text": message.text,
        "url": url,
        "folder": folder_name,
    }


def _save_jobs_to_file(jobs: list[dict[str, Any]], output_path: str | Path) -> None:
    """
    Save the list of job dictionaries to a temporary JSON file.

    Params:
        jobs: List of job dictionaries.
        output_path: Destination file path.
    """
    path = Path(output_path)
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("w", encoding="utf-8") as f:
        json.dump(jobs, f, ensure_ascii=False, indent=2)
