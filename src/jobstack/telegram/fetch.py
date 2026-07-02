"""Fetch job postings from Telegram channels in a specific folder.

Fetches messages from dialogs contained in a designated Telegram folder using
Telethon, formats them, and persists the raw items to a temporary JSON file.
"""

from __future__ import annotations

import asyncio
import json
import logging
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path
from typing import Any, Mapping

from telethon import TelegramClient
from telethon.errors import FloodWaitError
from telethon.tl.functions.messages import GetDialogFiltersRequest

from jobstack.telegram.auth import connect_client

logger = logging.getLogger(__name__)

DEFAULT_OUTPUT_PATH = "/tmp/jobstack_telegram_jobs.json"


@dataclass(frozen=True)
class FetchResult:
    """Posts and durable progress proposed by one Telegram fetch."""

    posts: list[dict[str, Any]]
    checkpoints: dict[int, int]
    discovered_channels: int
    failed_channels: list[int]


async def fetch_jobs(
    session_path: str | Path,
    api_id: int,
    api_hash: str,
    checkpoints: Mapping[int, int],
    bootstrap_since: datetime,
    folder_name: str = "HR",
    output_path: str | Path = DEFAULT_OUTPUT_PATH,
    delay_seconds: float = 0.5,
) -> FetchResult:
    """
    Fetch jobs from channels in the specified folder and save to a temporary file.

    Params:
        session_path: Path to the Telethon session file.
        api_id: Telegram API ID.
        api_hash: Telegram API hash.
        folder_name: Name of the Telegram folder to fetch from.
        checkpoints: Last successfully processed message ID by channel.
        bootstrap_since: Oldest message time for channels without checkpoints.
        output_path: File path to save the JSON output.
        delay_seconds: Delay in seconds between reading different channels.
    Returns:
        Text posts plus proposed per-channel high-water marks.
    """
    client = await connect_client(session_path, api_id, api_hash)
    try:
        peer_ids = await _resolve_folder_peers(client, folder_name)
        result = await _fetch_all_channels(
            client,
            peer_ids,
            checkpoints,
            bootstrap_since,
            delay_seconds,
            folder_name,
        )
        _save_jobs_to_file(result.posts, output_path)
        return result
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
    checkpoints: Mapping[int, int],
    bootstrap_since: datetime,
    delay: float,
    folder_name: str,
) -> FetchResult:
    """
    Iterate dialogs, match folder peer IDs, and fetch messages from each.

    Params:
        client: The authorized Telethon client.
        peer_ids: Set of folder peer IDs.
        checkpoints: Last successfully processed message ID by channel.
        bootstrap_since: Oldest message time for unseen channels.
        delay: Delay between channel fetches.
        folder_name: Folder name.
    Returns:
        Aggregated text posts and per-channel progress.
    """
    jobs: list[dict[str, Any]] = []
    proposed: dict[int, int] = {}
    failed: list[int] = []
    discovered = 0
    async for dialog in client.iter_dialogs():
        peer_id = getattr(dialog.entity, "id", None)
        if peer_id not in peer_ids:
            continue
        channel_id = int(peer_id)
        discovered += 1
        channel_result = await _fetch_channel_messages(
            client,
            dialog,
            checkpoints.get(channel_id),
            bootstrap_since,
            folder_name,
        )
        if channel_result is None:
            failed.append(channel_id)
            continue
        channel_jobs, high_water_mark = channel_result
        jobs.extend(channel_jobs)
        proposed[channel_id] = high_water_mark
        await asyncio.sleep(delay)
    return FetchResult(jobs, proposed, discovered, failed)


async def _fetch_channel_messages(
    client: TelegramClient,
    dialog: Any,
    checkpoint: int | None,
    bootstrap_since: datetime,
    folder_name: str,
) -> tuple[list[dict[str, Any]], int] | None:
    """
    Fetch and format messages from a single dialog.

    Params:
        client: The Telethon client.
        dialog: The Dialog object.
        checkpoint: Last successfully processed message ID, if any.
        bootstrap_since: Oldest message time for an unseen channel.
        folder_name: Folder name.

    Returns:
        Formatted text posts and observed high-water mark, or None on failure.
    """
    channel_id = getattr(dialog.entity, "id", None)
    for attempt in range(2):
        try:
            return await _get_messages(
                client,
                dialog,
                checkpoint,
                bootstrap_since,
                folder_name,
            )
        except FloodWaitError as exc:
            if attempt == 0:
                logger.warning("Flood wait hit: sleeping %d seconds", exc.seconds)
                await asyncio.sleep(exc.seconds)
                continue
            error: Exception = exc
        except Exception as exc:  # noqa: BLE001
            error = exc
        logger.warning(
            "Telegram channel fetch failed channel_id=%s error=%s",
            channel_id,
            type(error).__name__,
        )
        return None
    return None


async def _get_messages(
    client: TelegramClient,
    dialog: Any,
    checkpoint: int | None,
    bootstrap_since: datetime,
    folder_name: str,
) -> tuple[list[dict[str, Any]], int]:
    """
    Get messages from standard client history.

    Params:
        client: The Telethon client.
        dialog: The Dialog object.
        checkpoint: Last successfully processed message ID, if any.
        bootstrap_since: Oldest message time for an unseen channel.
        folder_name: Folder name.

    Returns:
        Formatted text posts and observed high-water mark.
    """
    channel_jobs: list[dict[str, Any]] = []
    high_water_mark = checkpoint or 0
    min_id = checkpoint or 0
    async for message in client.iter_messages(dialog, limit=None, min_id=min_id):
        high_water_mark = max(high_water_mark, int(message.id))
        if checkpoint is None and message.date and message.date < bootstrap_since:
            break
        if message.text and message.text.strip():
            channel_jobs.append(_format_message(dialog, message, folder_name))
    return channel_jobs, high_water_mark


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
