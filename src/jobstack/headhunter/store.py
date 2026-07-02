"""Persistence module for storing raw and normalized Headhunter jobs in SQLite."""

from __future__ import annotations

import hashlib
import json
import sqlite3
from datetime import datetime, timezone
from typing import Any

from jobstack.telegram.store import detect_work_mode


def save_raw_jobs(conn: sqlite3.Connection, jobs: list[dict[str, Any]]) -> None:
    """
    Save raw Headhunter job payloads to raw_headhunter_jobs table.

    Params:
        conn: SQLite connection.
        jobs: List of raw job dictionaries.
    """
    query = """
    INSERT OR REPLACE INTO raw_headhunter_jobs (
        vacancy_id, payload_json, fetched_at, fingerprint
    ) VALUES (?, ?, ?, ?)
    """
    now = datetime.now(timezone.utc).isoformat()
    rows = []
    for job in jobs:
        vid = str(job["_vacancy_id"])
        payload = json.dumps(job)
        body = strip_html(job.get("description") or "")
        fingerprint = hashlib.sha256(f"{vid}|{body[:256]}".encode()).hexdigest()
        rows.append((vid, payload, now, fingerprint))
    with conn:
        conn.executemany(query, rows)


def save_normalized_ads(conn: sqlite3.Connection, jobs: list[dict[str, Any]]) -> None:
    """
    Normalize Headhunter jobs and upsert them into the ads table.

    Params:
        conn: SQLite connection.
        jobs: List of raw job dictionaries.
    """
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
        updated_at = excluded.updated_at
    """
    now = datetime.now(timezone.utc).isoformat()
    rows = [_build_ad_row(job, now) for job in jobs]
    with conn:
        conn.executemany(query, rows)


def strip_html(html: str) -> str:
    """Strip HTML tags and collapse whitespace."""
    import re

    clean = re.sub(r"<[^>]+>", " ", html)
    return " ".join(clean.split())


def _build_ad_row(job: dict[str, Any], now: str) -> dict[str, Any]:
    """Map raw job payload to ads row dictionary."""
    vid = str(job["_vacancy_id"])
    title = job.get("title") or job.get("name") or ""
    body = strip_html(job.get("description") or "")
    url = job.get("_url") or f"https://hh.ru/vacancy/{vid}"
    fingerprint = hashlib.sha256(f"{vid}|{body[:256]}".encode()).hexdigest()

    org = job.get("hiringOrganization")
    employer = str(org.get("name") or "") if isinstance(org, dict) else ""

    loc = ""
    job_loc = job.get("jobLocation")
    if isinstance(job_loc, dict):
        addr = job_loc.get("address")
        if isinstance(addr, dict):
            loc = next(
                (
                    str(addr[k])
                    for k in ("addressLocality", "addressRegion", "addressCountry")
                    if addr.get(k)
                ),
                "",
            )

    pub_at = job.get("datePosted") or now
    return {
        "fingerprint": fingerprint,
        "source_fingerprint": fingerprint,
        "source": "hh",
        "title": title,
        "published_at": pub_at,
        "added_at": now,
        "updated_at": now,
        "body": body,
        "channel": None,
        "employer": employer or None,
        "location": loc or None,
        "work_mode": detect_work_mode(body),
        "salary": None,
        "contacts": "[]",
        "url": url,
    }
