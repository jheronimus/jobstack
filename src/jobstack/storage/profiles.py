"""AI provider profile storage operations.

Profiles hold OpenAI-compatible endpoint credentials selectable in the web
UI. Exactly one profile may be active; the active profile drives all AI
calls (collection filtering, classification, digest pipeline, health checks).
"""

from __future__ import annotations

import sqlite3
from typing import Any


def list_ai_profiles(conn: sqlite3.Connection) -> list[dict[str, Any]]:
    """Return all AI profiles, active first, then by id."""
    rows = conn.execute(
        "SELECT id, name, endpoint, api_key, model, is_active "
        "FROM ai_profiles ORDER BY is_active DESC, id ASC;"
    ).fetchall()
    return [dict(row) for row in rows]


def get_active_ai_profile(conn: sqlite3.Connection) -> dict[str, Any] | None:
    """Return the currently active AI profile, or None if none is active."""
    row = conn.execute(
        "SELECT id, name, endpoint, api_key, model, is_active "
        "FROM ai_profiles WHERE is_active = 1 LIMIT 1;"
    ).fetchone()
    return dict(row) if row else None


def upsert_ai_profile(
    conn: sqlite3.Connection,
    *,
    profile_id: int | None,
    name: str,
    endpoint: str,
    api_key: str,
    model: str,
    is_active: bool = False,
) -> int:
    """Insert a new profile or update an existing one, returning its id.

    If ``is_active`` is true, the profile becomes the single active one.
    """
    if profile_id:
        conn.execute(
            "UPDATE ai_profiles SET name = ?, endpoint = ?, api_key = ?, "
            "model = ? WHERE id = ?;",
            (name, endpoint, api_key, model, profile_id),
        )
        if is_active:
            set_active_ai_profile(conn, profile_id)
        return profile_id

    cursor = conn.execute(
        "INSERT INTO ai_profiles (name, endpoint, api_key, model, is_active) "
        "VALUES (?, ?, ?, ?, 0);",
        (name, endpoint, api_key, model),
    )
    if cursor.lastrowid is None:
        raise RuntimeError("Failed to insert AI profile.")
    new_id = int(cursor.lastrowid)
    if is_active:
        set_active_ai_profile(conn, new_id)
    return new_id


def set_active_ai_profile(conn: sqlite3.Connection, profile_id: int) -> None:
    """Mark one profile active and clear all others."""
    conn.execute("UPDATE ai_profiles SET is_active = 0;")
    conn.execute("UPDATE ai_profiles SET is_active = 1 WHERE id = ?;", (profile_id,))


def delete_ai_profile(conn: sqlite3.Connection, profile_id: int) -> None:
    """Delete a profile.

    If the deleted profile was the active one, the first remaining profile
    (by id) is activated so there is always exactly one active profile.
    """
    row = conn.execute(
        "SELECT is_active FROM ai_profiles WHERE id = ?;", (profile_id,)
    ).fetchone()
    conn.execute("DELETE FROM ai_profiles WHERE id = ?;", (profile_id,))
    if row and row["is_active"]:
        first = conn.execute(
            "SELECT id FROM ai_profiles ORDER BY id ASC LIMIT 1;"
        ).fetchone()
        if first:
            conn.execute(
                "UPDATE ai_profiles SET is_active = 1 WHERE id = ?;", (first["id"],)
            )
