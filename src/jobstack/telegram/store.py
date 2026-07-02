"""Persistence module for storing raw and normalized Telegram job ads in SQLite.

Provides functions to save raw Telegram posts and extract features using
deterministic heuristics to upsert structured job records.
"""

from __future__ import annotations

import hashlib
import json
import re
import sqlite3
from datetime import datetime, timedelta, timezone
from typing import Any

_EMAIL_RE = re.compile(r"[\w\.-]+@[\w\.-]+\.\w+")
_TG_RE = re.compile(r"(?<!\w)@([A-Za-z0-9_]{4,})\b")
_URL_RE = re.compile(r"https?://[^\s\)]+")

_CURRENCY_RE = re.compile(r"(руб|₽|rur|usd|\$|eur|€)", re.I)
_SALARY_RANGE_RE = re.compile(
    r"(?i)(?:от|до)?\s*(\d[\d\s]*)\s*(?:до|-|–|—)\s*(\d[\d\s]*)\s*(?:руб|₽|rur|usd|\$|eur|€)",
)
_SALARY_SINGLE_RE = re.compile(
    r"(?i)(от|до)\s*(\d[\d\s]*)\s*(?:руб|₽|rur|usd|\$|eur|€)",
)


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


def prune_retained_data(conn: sqlite3.Connection, now: datetime) -> None:
    """Delete large persisted records older than their retention windows."""
    raw_cutoff = (now - timedelta(days=7)).isoformat()
    ad_cutoff = (now - timedelta(days=90)).isoformat()
    attempt_cutoff = (now - timedelta(days=30)).isoformat()
    with conn:
        conn.execute(
            "DELETE FROM raw_telegram_posts WHERE fetched_at < ?;",
            (raw_cutoff,),
        )
        conn.execute("DELETE FROM ads WHERE added_at < ?;", (ad_cutoff,))
        conn.execute(
            "DELETE FROM ai_attempts WHERE created_at < ?;",
            (attempt_cutoff,),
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
    now = datetime.now(timezone.utc).isoformat()
    query = """
    INSERT INTO ads (
        fingerprint, source_fingerprint, source, title,
        published_at, added_at, updated_at,
        body, channel, employer, location, work_mode, salary, contacts, url
    ) VALUES (
        :fingerprint, :source_fingerprint, :source, :title,
        :published_at, :added_at, :updated_at,
        :body, :channel, :employer, :location, :work_mode, :salary, :contacts, :url
    )
    ON CONFLICT(fingerprint) DO UPDATE SET
        source_fingerprint = excluded.source_fingerprint,
        source = excluded.source,
        title = excluded.title,
        published_at = excluded.published_at,
        updated_at = excluded.updated_at,
        body = excluded.body,
        channel = excluded.channel,
        employer = excluded.employer,
        location = excluded.location,
        work_mode = excluded.work_mode,
        salary = excluded.salary,
        contacts = excluded.contacts,
        url = excluded.url
    """
    rows = [_build_ad_row(p, now) for p in posts]
    with conn:
        conn.executemany(query, rows)


def _build_ad_row(post: dict[str, Any], now: str) -> dict[str, Any]:
    """Map post dict and extracted features to database row values."""
    text = post.get("text") or post.get("body") or post.get("description") or ""
    salary_dict = post.get("salary") or parse_salary(text)

    # Handle potentially nested salary dict from LLM
    if isinstance(salary_dict, str):
        try:
            salary_dict = json.loads(salary_dict)
        except json.JSONDecodeError:
            salary_dict = None

    channel = (
        post.get("channel_username")
        or post.get("channel_title")
        or post.get("channel")
        or ""
    )
    work_mode = post.get("work_mode") or post.get("mode") or detect_work_mode(text)

    fingerprint = post.get("fingerprint") or _compute_fingerprint(text)
    return {
        "fingerprint": fingerprint,
        "source_fingerprint": post.get("source_fingerprint") or fingerprint,
        "source": post.get("source") or "telegram",
        "title": post.get("title"),
        "published_at": post.get("published_at") or now,
        "added_at": now,
        "updated_at": now,
        "body": text,
        "channel": channel,
        "employer": post.get("employer") or post.get("company"),
        "location": post.get("location"),
        "work_mode": work_mode,
        "salary": json.dumps(salary_dict) if salary_dict else None,
        "contacts": json.dumps(post.get("contacts") or _extract_contacts(text)),
        "url": post.get("url"),
    }


def _compute_fingerprint(text: str) -> str:
    """Compute stable SHA-256 fingerprint for text."""
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def detect_work_mode(text: str) -> str:
    """Detect WorkMode from job post text."""
    lower = text.lower()
    has_remote = any(w in lower for w in ("удален", "удалён", "remote", "дистант"))
    has_hybrid = any(w in lower for w in ("гибрид", "hybrid"))
    has_office = any(w in lower for w in ("офис", "office", "онсайт", "onsite"))
    if has_remote and (has_hybrid or has_office):
        return "remote_or_hybrid"
    if has_remote:
        return "remote"
    if has_hybrid:
        return "hybrid"
    if has_office:
        return "office"
    return "unclear"


def _extract_contacts(text: str) -> list[str]:
    """Extract emails, handles, and URLs from job post text."""
    contacts: list[str] = []
    contacts.extend(_EMAIL_RE.findall(text))
    contacts.extend(f"@{h}" for h in _TG_RE.findall(text))
    contacts.extend(_URL_RE.findall(text))
    return list(dict.fromkeys(contacts))


def parse_salary(text: str) -> dict[str, Any] | None:
    """Parse salary from text, returning dict with from, to, and currency."""
    m_range = _SALARY_RANGE_RE.search(text)
    if m_range:
        return _make_salary_dict(m_range.group(1), m_range.group(2), text)
    m_single = _SALARY_SINGLE_RE.search(text)
    if m_single:
        val = m_single.group(2)
        is_from = m_single.group(1).lower() == "от"
        return _make_salary_dict(
            val if is_from else None,
            None if is_from else val,
            text,
        )
    return None


def _make_salary_dict(
    from_val: str | None,
    to_val: str | None,
    text: str,
) -> dict[str, Any]:
    """Build standardized salary dictionary."""
    curr_m = _CURRENCY_RE.search(text)
    curr = curr_m.group(0) if curr_m else None
    return {
        "from_amount": int(re.sub(r"\s+", "", from_val)) if from_val else None,
        "to_amount": int(re.sub(r"\s+", "", to_val)) if to_val else None,
        "currency": curr,
    }
