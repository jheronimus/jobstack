"""Fetch job postings from Telegram channels in a specific folder.

Fetches messages from dialogs contained in a designated Telegram folder using
Telethon and returns formatted posts with per-channel progress.
"""

from __future__ import annotations

import asyncio
import logging
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path
from typing import Any, Mapping

from telethon import TelegramClient
from telethon.errors import FloodWaitError
from telethon.tl.functions.messages import GetDialogFiltersRequest

from jobstack.agent.retry import with_retry
from jobstack.telegram.auth import connect_client

logger = logging.getLogger(__name__)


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
    delay_seconds: float = 0.5,
    client: TelegramClient | None = None,
) -> FetchResult:
    """
    Fetch jobs from channels across all user folders.

    Params:
        session_path: Path to the Telethon session file.
        api_id: Telegram API ID.
        api_hash: Telegram API hash.
        checkpoints: Last successfully processed message ID by channel.
        bootstrap_since: Oldest message time for channels without checkpoints.
        delay_seconds: Delay in seconds between reading different channels.
        client: Optional pre-connected Telethon client to reuse. When given,
            the connection is assumed established and authorized; a dropped
            connection is reconnected before reuse. Ownership stays with the
            caller (used to share a single session across the app).
    Returns:
        Text posts plus proposed per-channel high-water marks.
    """
    owns_client = client is None
    if client is None:
        client = await connect_client(session_path, api_id, api_hash)
    try:
        return await with_retry(
            lambda: _run_fetch(client, checkpoints, bootstrap_since, delay_seconds),
            attempts=2,
            base_delay=1.0,
            max_delay=5.0,
            is_retryable=_is_disconnected_error,
            label="Telegram fetch",
        )
    finally:
        if owns_client:
            await client.disconnect()


def _is_disconnected_error(exc: Exception) -> bool:
    """Return True when *exc* means the MTProto connection was unusable."""
    return isinstance(exc, ConnectionError) and str(exc) == (
        "Cannot send requests while disconnected"
    )


async def _run_fetch(
    client: TelegramClient,
    checkpoints: Mapping[int, int],
    bootstrap_since: datetime,
    delay_seconds: float,
) -> FetchResult:
    """
    Run one fetch attempt, reconnecting a dropped shared client first.

    Params:
        client: The authorized Telethon client to reuse.
        checkpoints: Last successfully processed message ID by channel.
        bootstrap_since: Oldest message time for unseen channels.
        delay_seconds: Delay between channel fetches.

    Returns:
        One fetch result.
    """
    if not client.is_connected():
        logger.warning("Telegram client disconnected; reconnecting before fetch")
        await client.connect()
    channel_to_folder = await _resolve_all_folders(client)
    return await _fetch_all_channels(
        client,
        channel_to_folder,
        checkpoints,
        bootstrap_since,
        delay_seconds,
    )


async def _resolve_all_folders(client: TelegramClient) -> dict[int, str]:
    """
    Resolve all user folders and their channel IDs.

    If a channel is present in multiple folders, it defaults to 'shared'.

    Params:
        client: The authorized Telethon client.

    Returns:
        Mapping of channel ID to folder name.
    """
    result = await client(GetDialogFiltersRequest())
    filters = getattr(result, "filters", result) or []
    channel_folders: dict[int, list[str]] = {}
    for filt in filters:
        title = getattr(filt, "title", None)
        title_text = (
            getattr(title, "text", title) if not isinstance(title, str) else title
        )
        if not title_text:
            continue
        for pid in _extract_peer_ids(filt):
            if pid not in channel_folders:
                channel_folders[pid] = []
            channel_folders[pid].append(title_text)

    resolved = {}
    for pid, folders in channel_folders.items():
        if len(folders) == 1:
            resolved[pid] = folders[0]
        else:
            resolved[pid] = "shared"
    return resolved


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
    channel_to_folder: dict[int, str],
    checkpoints: Mapping[int, int],
    bootstrap_since: datetime,
    delay: float,
) -> FetchResult:
    """
    Iterate dialogs, match folder peer IDs, and fetch messages from each.

    Params:
        client: The authorized Telethon client.
        channel_to_folder: Mapping of channel ID to its target folder name.
        checkpoints: Last successfully processed message ID by channel.
        bootstrap_since: Oldest message time for unseen channels.
        delay: Delay between channel fetches.
    Returns:
        Aggregated text posts and per-channel progress.
    """
    jobs: list[dict[str, Any]] = []
    proposed: dict[int, int] = {}
    failed: list[int] = []
    discovered = 0
    async for dialog in client.iter_dialogs():
        peer_id = getattr(dialog.entity, "id", None)
        if peer_id not in channel_to_folder:
            continue
        channel_id = int(peer_id)
        discovered += 1
        folder_name = channel_to_folder[channel_id]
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
    try:
        return await with_retry(
            lambda: _get_messages(
                client,
                dialog,
                checkpoint,
                bootstrap_since,
                folder_name,
            ),
            attempts=3,
            base_delay=1.0,
            max_delay=60.0,
            is_retryable=lambda exc: isinstance(exc, FloodWaitError),
            delay_for=lambda exc: (
                exc.seconds if isinstance(exc, FloodWaitError) else None
            ),
            label=f"Telegram channel fetch {channel_id}",
        )
    except Exception as exc:  # noqa: BLE001
        logger.warning(
            "Telegram channel fetch failed channel_id=%s error=%s",
            channel_id,
            type(exc).__name__,
        )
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
