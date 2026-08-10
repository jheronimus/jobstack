"""Headhunter normalization: raw vacancy payloads to normalized ad dicts.

Pure transformations shared by persistence, enrichment, and the runner layer.
Callers own connections and orchestration; this module has no I/O.
"""

from __future__ import annotations

import hashlib
import re
from typing import Any

from jobstack.storage.ads import detect_work_mode

_HTML_TAG_RE = re.compile(r"<[^>]+>")


def strip_html(html: str) -> str:
    """Strip HTML tags and collapse whitespace."""
    clean = _HTML_TAG_RE.sub(" ", html)
    return " ".join(clean.split())


def vacancy_fingerprint(vacancy_id: str, body: str) -> str:
    """Stable SHA-256 fingerprint for a Headhunter vacancy."""
    return hashlib.sha256(f"{vacancy_id}|{body[:256]}".encode()).hexdigest()


def normalize_job(job: dict[str, Any]) -> dict[str, Any]:
    """Map a raw Headhunter JSON-LD payload to a normalized ad dict."""
    vid = str(job["_vacancy_id"])
    title = job.get("title") or job.get("name") or ""
    body = strip_html(job.get("description") or "")
    url = job.get("_url") or f"https://hh.ru/vacancy/{vid}"
    fingerprint = vacancy_fingerprint(vid, body)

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
