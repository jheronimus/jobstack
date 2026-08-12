"""Headhunter job search and fetch automation (headless HTTP, no browser).

Fetches hh.ru search-result and vacancy pages over plain HTTPS using
browser TLS/HTTP2 impersonation (curl_cffi). No Selenium and no cookies:
the pages used here are public. Returns the same normalized vacancy dicts
as before, parsed from the ``application/ld+json`` JobPosting payloads.
"""

from __future__ import annotations

import asyncio
import json
import logging
import random
import re
import time
from functools import partial
from pathlib import Path
from typing import Any
from urllib.parse import urlencode

from curl_cffi import requests as http

from jobstack.agent.retry import with_retry_sync

logger = logging.getLogger(__name__)

HH_BASE = "https://hh.ru"
SEARCH_PATH = "/search/vacancy"
IMPERSONATE = "chrome"
AREA = 113
PAGE_DELAY_SECONDS = 1.5
DETAIL_DELAY_SECONDS = 1.0


def _new_session() -> http.Session:
    """Create a curl_cffi session impersonating a real Chrome client."""
    return http.Session(impersonate=IMPERSONATE, timeout=20.0)


def _jitter(base: float) -> float:
    """Randomize a base delay so request pacing is not deterministic.

    Deterministic inter-request delays are a classic bot signature; a
    jittered window (here 0.5x-1.6x of the base) looks far more human.
    """
    return round(base * random.uniform(0.5, 1.6), 2)


async def fetch_vacancies(
    cookies_path: Path | None = None,
    search_queries: list[str] | None = None,
    limit_per_query: int = 20,
) -> list[dict[str, Any]]:
    """Fetch vacancies matching search queries from Headhunter.

    Uses browser TLS/HTTP2 impersonation over plain HTTP; the pages are
    public so no cookies or real browser are required.
    """
    queries = search_queries or ["product manager", "project manager"]
    return await asyncio.to_thread(_fetch_vacancies_sync, queries, limit_per_query)


def _fetch_vacancies_sync(
    search_queries: list[str],
    limit_per_query: int,
) -> list[dict[str, Any]]:
    """Synchronously run vacancy fetching inside one HTTP session."""
    vacancies: list[dict[str, Any]] = []
    session = _new_session()
    try:
        vacancy_ids = _collect_vacancy_ids(session, search_queries, limit_per_query)
        logger.info(
            "HH fetch: %d unique vacancy ids from %d query/queries",
            len(vacancy_ids),
            len(search_queries),
        )
        skipped = 0
        total = len(vacancy_ids)
        for index, vid in enumerate(vacancy_ids, start=1):
            try:
                html = _get_with_retry(
                    session,
                    f"{HH_BASE}/vacancy/{vid}",
                    label=f"HH vacancy page {vid}",
                )
                time.sleep(_jitter(DETAIL_DELAY_SECONDS))
                payload = find_first_ld_json(html)
                if payload and payload.get("@type") == "JobPosting":
                    payload["_vacancy_id"] = vid
                    payload["_url"] = f"{HH_BASE}/vacancy/{vid}"
                    vacancies.append(payload)
                else:
                    skipped += 1
            except Exception:  # noqa: BLE001
                skipped += 1
            if index % 10 == 0 or index == total:
                logger.info(
                    "HH fetch progress: %d/%d vacancy pages, %d jobs fetched",
                    index,
                    total,
                    len(vacancies),
                )
        logger.info("HH fetch done: fetched=%d skipped=%d", len(vacancies), skipped)
    finally:
        session.close()
    return vacancies


def _get_with_retry(session: http.Session, url: str, *, label: str) -> str:
    """GET *url* with retries, returning the decoded HTML."""
    return with_retry_sync(
        partial(_get, session, url),
        attempts=3,
        base_delay=1.0,
        max_delay=10.0,
        label=label,
    )


def _get(session: http.Session, url: str) -> str:
    """GET *url* and return the decoded HTML, raising on HTTP errors."""
    response = session.get(url)
    response.raise_for_status()
    return response.text


def _collect_vacancy_ids(
    session: http.Session,
    search_queries: list[str],
    limit_per_query: int,
) -> list[str]:
    """Retrieve vacancy IDs for search queries using paginated search."""
    vids: list[str] = []
    seen: set[str] = set()
    for query in search_queries:
        query_start = len(vids)
        query_count = 0
        for page in range(5):
            if query_count >= limit_per_query:
                break
            params = {
                "text": query,
                "search_field": "name",
                "area": AREA,
                "page": page,
            }
            url = f"{HH_BASE}{SEARCH_PATH}?{urlencode(params)}"
            try:
                html = _get_with_retry(session, url, label=f"HH search page {url}")
                time.sleep(_jitter(PAGE_DELAY_SECONDS))
                query_count = _extract_ids_from_html(
                    html, vids, seen, query_count, limit_per_query
                )
            except Exception as exc:  # noqa: BLE001
                logger.warning(
                    "HH search page failed for query=%r page=%d: %s",
                    query,
                    page,
                    exc,
                )
                break
        logger.info(
            "HH search query=%r found=%d ids (cumulative %d)",
            query,
            len(vids) - query_start,
            len(vids),
        )
    return vids


def _extract_ids_from_html(
    html: str,
    vids: list[str],
    seen: set[str],
    query_count: int,
    limit: int,
) -> int:
    """Find vacancy links in HTML, extract numeric IDs, and count toward limit."""
    for url in _vacancy_urls_from_html(html):
        if query_count >= limit:
            break
        match = re.search(r"/vacancy/(\d+)", url)
        if match and match.group(1) not in seen:
            seen.add(match.group(1))
            vids.append(match.group(1))
            query_count += 1
    return query_count


def _vacancy_urls_from_html(html: str) -> list[str]:
    """Extract unique hh.ru vacancy URLs from search page HTML."""
    urls: list[str] = []
    seen: set[str] = set()
    for match in re.finditer(r'href="([^"]*/vacancy/\d+[^"]*)"', html):
        vid = re.search(r"/vacancy/(\d+)", match.group(1))
        if vid:
            url = f"{HH_BASE}/vacancy/{vid.group(1)}"
            if url not in seen:
                seen.add(url)
                urls.append(url)
    return urls


def find_first_ld_json(html: str) -> dict[str, Any] | None:
    """Find and parse the first application/ld+json script tag."""
    pattern = re.compile(
        r'<script[^>]+type=["\']application/ld\+json["\'][^>]*>(.*?)</script>',
        re.DOTALL | re.IGNORECASE,
    )
    for match in pattern.finditer(html):
        try:
            payload = json.loads(match.group(1).strip())
            if isinstance(payload, dict):
                return payload
        except Exception:  # noqa: BLE001
            pass
    return None
