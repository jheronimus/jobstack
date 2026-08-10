"""Persistence module for raw and normalized Headhunter jobs in SQLite."""

from __future__ import annotations

import json
import sqlite3
from datetime import datetime, timezone
from typing import Any

from jobstack.headhunter.normalize import normalize_job, strip_html, vacancy_fingerprint
from jobstack.storage.ads import build_ad_row, upsert_ads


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
        fingerprint = vacancy_fingerprint(vid, body)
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
        build_ad_row(normalize_job(job), source="hh", fallback_extract=False)
        for job in jobs
    ]
    upsert_ads(conn, rows)
