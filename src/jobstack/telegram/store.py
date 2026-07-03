"""Persistence module for raw Telegram posts and channel checkpoints.

Normalized ads are handed to storage/ads.py for persistence in the shared ads
pool.
"""

from __future__ import annotations

import hashlib
import json
import sqlite3
from typing import Any

from jobstack.storage.ads import build_ad_row, upsert_ads


def load_channel_checkpoints(conn: sqlite3.Connection) -> dict[int, int]:
    """Load Telegram channel high-water marks."""
    rows = conn.execute(
        "SELECT channel_id, last_message_id FROM telegram_channel_checkpoints;"
    )
    return {int(row[0]): int(row[1]) for row in rows}


def save_channel_checkpoints(
    conn: sqlite3.Connection,
    checkpoints: dict[int, int],
    updated_at: str,
) -> None:
    """Insert or monotonically advance Telegram channel high-water marks."""
    rows = [
        (channel_id, message_id, updated_at)
        for channel_id, message_id in checkpoints.items()
    ]
    with conn:
        conn.executemany(
            """
            INSERT INTO telegram_channel_checkpoints (
                channel_id, last_message_id, updated_at
            ) VALUES (?, ?, ?)
            ON CONFLICT(channel_id) DO UPDATE SET
                last_message_id = excluded.last_message_id,
                updated_at = excluded.updated_at
            WHERE excluded.last_message_id
                > telegram_channel_checkpoints.last_message_id;
            """,
            rows,
        )


def save_raw_posts(
    conn: sqlite3.Connection,
    posts: list[dict[str, Any]],
) -> None:
    """
    Save raw Telegram posts to raw_telegram_posts table.

    Params:
        conn: SQLite connection.
        posts: List of fetched job post dictionaries.
    """
    query = """
    INSERT OR IGNORE INTO raw_telegram_posts (
        channel_id, message_id, folder, payload_json, fetched_at, fingerprint
    ) VALUES (?, ?, ?, ?, ?, ?)
    """
    rows = [
        (
            p["channel_id"],
            p["message_id"],
            p["folder"],
            json.dumps(p),
            p["published_at"],
            _compute_fingerprint(p["text"]),
        )
        for p in posts
    ]
    with conn:
        conn.executemany(query, rows)


def save_normalized_ads(
    conn: sqlite3.Connection,
    posts: list[dict[str, Any]],
) -> None:
    """
    Parse raw posts and upsert them as job ads to the ads table.

    Params:
        conn: SQLite connection.
        posts: List of fetched job post dictionaries.
    """
    rows = [build_ad_row(post, source="telegram") for post in posts]
    upsert_ads(conn, rows)


def load_raw_post(
    conn: sqlite3.Connection,
    source_fingerprint: str,
) -> dict[str, object] | None:
    """Load the most recent raw Telegram payload for a source fingerprint."""
    row = conn.execute(
        "SELECT payload_json FROM raw_telegram_posts WHERE fingerprint = ? "
        "ORDER BY fetched_at DESC LIMIT 1",
        (source_fingerprint,),
    ).fetchone()
    if row is None:
        return None
    payload = json.loads(row[0])
    return payload if isinstance(payload, dict) else None


def _compute_fingerprint(text: str) -> str:
    """Compute stable SHA-256 fingerprint for text."""
    return hashlib.sha256(text.encode("utf-8")).hexdigest()
