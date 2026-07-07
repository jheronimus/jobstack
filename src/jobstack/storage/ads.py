"""Shared persistence seam for the normalized job ads pool.

Owns reads, writes, cleanup, and canonical row building for the shared `ads`
table. Source collectors produce normalized ad dictionaries; this module turns
them into durable rows.
"""

from __future__ import annotations

import hashlib
import json
import re
import sqlite3
from datetime import datetime, timedelta, timezone
from typing import Any

import aiosqlite

_EMAIL_RE = re.compile(r"[\w\.-]+@[\w\.-]+\.\w+")
_TG_RE = re.compile(r"(?<!\w)@([A-Za-z0-9_]{4,})\b")

_CURRENCY_RE = re.compile(r"(руб|₽|rur|usd|\$|eur|€)", re.I)
_SALARY_RANGE_RE = re.compile(
    r"(?i)(?:от|до)?\s*(\d[\d\s]*)\s*(?:до|-|–|—)\s*(\d[\d\s]*)\s*(?:руб|₽|rur|usd|\$|eur|€)",
)
_SALARY_SINGLE_RE = re.compile(
    r"(?i)(от|до)\s*(\d[\d\s]*)\s*(?:руб|₽|rur|usd|\$|eur|€)",
)


def load_pending_ads(conn: sqlite3.Connection, run_id: int) -> list[dict[str, Any]]:
    """Load ads added after the prior successful digest and before this run."""
    rows = conn.execute(
        """
        SELECT * FROM ads
        WHERE added_at > COALESCE((
            SELECT MAX(completed_at) FROM pipeline_runs
            WHERE status = 'success' AND id < ?
        ), '')
        AND added_at <= (
            SELECT started_at FROM pipeline_runs WHERE id = ?
        )
        ORDER BY added_at, fingerprint
        """,
        (run_id, run_id),
    ).fetchall()
    return [dict(row) for row in rows]


def upsert_ads(conn: sqlite3.Connection, ads: list[dict[str, Any]]) -> None:
    """Insert or update normalized ads in the shared ads table."""
    query = """
    INSERT INTO ads (
        fingerprint, source_fingerprint, source, title,
        published_at, added_at, updated_at,
        body, channel, employer, location,
        work_mode, salary, contacts, url, responsibilities
    ) VALUES (
        :fingerprint, :source_fingerprint, :source, :title,
        :published_at, :added_at, :updated_at,
        :body, :channel, :employer, :location,
        :work_mode, :salary, :contacts, :url, :responsibilities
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
        url = excluded.url,
        responsibilities = excluded.responsibilities
    """
    with conn:
        conn.executemany(query, ads)


async def save_digest(
    db: aiosqlite.Connection,
    user_id: int,
    digest_text: str,
) -> None:
    """Record a delivered digest for the user."""
    await db.execute(
        "INSERT INTO digests (telegram_id, created_at, digest_text) VALUES (?, ?, ?)",
        (user_id, datetime.now(timezone.utc).isoformat(), digest_text),
    )
    await db.commit()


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


def build_ad_row(
    post: dict[str, Any],
    *,
    source: str,
    now: str | None = None,
    fallback_extract: bool = True,
) -> dict[str, Any]:
    """Map a normalized post to a canonical ads row dictionary.

    Params:
        post: Normalized ad dict from a collector.
        source: Source identifier, e.g. "telegram" or "hh".
        now: Optional ISO timestamp for added_at/updated_at.
        fallback_extract: When True, extract salary, contacts, and work mode
            from the body if missing. Headhunter passes False because its
            payloads are already structured.

    Returns:
        Row dict ready for upsert_ads.
    """
    if now is None:
        now = datetime.now(timezone.utc).isoformat()

    text = post.get("text") or post.get("body") or post.get("description") or ""
    fingerprint = str(post.get("fingerprint") or _compute_fingerprint(text))
    source_fingerprint = str(post.get("source_fingerprint") or fingerprint)

    salary = _prepare_salary(post.get("salary"), text, fallback_extract)
    contacts = _prepare_contacts(post.get("contacts"), text, fallback_extract)
    work_mode = _prepare_work_mode(post, text, fallback_extract)

    channel = (
        post.get("channel_username") or post.get("channel_title") or post.get("channel")
    )

    return {
        "fingerprint": fingerprint,
        "source_fingerprint": source_fingerprint,
        "source": source,
        "title": post.get("title"),
        "published_at": post.get("published_at") or now,
        "added_at": now,
        "updated_at": now,
        "body": text,
        "channel": channel,
        "employer": post.get("employer") or post.get("company"),
        "location": post.get("location"),
        "work_mode": work_mode,
        "salary": salary,
        "contacts": contacts,
        "url": post.get("url"),
        "responsibilities": post.get("responsibilities"),
    }


def _prepare_salary(
    value: Any,
    text: str,
    fallback_extract: bool,
) -> str | None:
    salary = value
    if isinstance(salary, str):
        try:
            salary = json.loads(salary)
        except json.JSONDecodeError:
            salary = None
    if salary is None and fallback_extract:
        salary = parse_salary(text)
    return json.dumps(salary) if salary else None


def _prepare_contacts(
    value: Any,
    text: str,
    fallback_extract: bool,
) -> str:
    if value is None and fallback_extract:
        value = _extract_contacts(text)
    if isinstance(value, list):
        return json.dumps(value)
    if isinstance(value, str):
        return value
    return "[]"


def _prepare_work_mode(
    post: dict[str, Any],
    text: str,
    fallback_extract: bool,
) -> str:
    mode = post.get("work_mode") or post.get("mode")
    if not mode and fallback_extract:
        mode = detect_work_mode(text)
    return mode or "unclear"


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
    """Extract emails and handles from job post text."""
    contacts: list[str] = []
    contacts.extend(_EMAIL_RE.findall(text))
    contacts.extend(f"@{h}" for h in _TG_RE.findall(text))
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
