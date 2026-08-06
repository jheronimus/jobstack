"""Persistence module for raw and normalized Headhunter jobs in SQLite."""

from __future__ import annotations

import hashlib
import json
import re
import sqlite3
from datetime import datetime, timezone
from typing import Any

from jobstack.storage.ads import build_ad_row, detect_work_mode, upsert_ads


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
    rows = [
        build_ad_row(_normalize_job(job), source="hh", fallback_extract=False)
        for job in jobs
    ]
    upsert_ads(conn, rows)


def strip_html(html: str) -> str:
    """Strip HTML tags and collapse whitespace."""
    clean = re.sub(r"<[^>]+>", " ", html)
    return " ".join(clean.split())


def _normalize_job(job: dict[str, Any]) -> dict[str, Any]:
    """Map a raw Headhunter JSON-LD payload to a normalized ad dict."""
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

    return {
        "fingerprint": fingerprint,
        "source_fingerprint": fingerprint,
        "title": title,
        "body": body,
        "published_at": job.get("datePosted"),
        "url": url,
        "employer": employer or None,
        "location": loc or None,
        "work_mode": detect_work_mode(body),
        "salary": None,
        "contacts": "[]",
        "responsibilities": job.get("responsibilities"),
    }
