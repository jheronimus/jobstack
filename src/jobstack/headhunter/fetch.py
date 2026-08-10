"""Headhunter job search and fetch automation.

Provides capabilities to search Headhunter, extract job vacancy IDs,
and retrieve detailed vacancy metadata from page script structures.
"""

from __future__ import annotations

import asyncio
import json
import re
import time
from functools import partial
from pathlib import Path
from typing import Any
from urllib.parse import urlencode

from selenium import webdriver
from selenium.webdriver.common.by import By

from jobstack.agent.retry import with_retry_sync
from jobstack.headhunter.auth import make_hh_session


async def fetch_vacancies(
    cookies_path: Path | None,
    search_queries: list[str] | None = None,
    limit_per_query: int = 20,
    cookies: list[dict[str, Any]] | None = None,
) -> list[dict[str, Any]]:
    """
    Fetch vacancies matching search queries from Headhunter.

    Params:
        cookies_path: Path to the cookies JSON file (optional).
        search_queries: Search queries to run.
        limit_per_query: Max vacancies to retrieve per query.
        cookies: Optional list of parsed cookie dictionaries.
    Returns:
        List of parsed vacancy dictionaries.
    """
    if cookies is None:
        if not cookies_path:
            raise ValueError("Either cookies or cookies_path must be provided.")
        with cookies_path.open(encoding="utf-8") as f:
            cookies = json.load(f)
    queries = search_queries or ["product manager", "project manager"]
    return await asyncio.to_thread(
        _fetch_vacancies_sync,
        cookies,
        queries,
        limit_per_query,
    )


def _fetch_vacancies_sync(
    cookies: list[dict[str, Any]],
    search_queries: list[str],
    limit_per_query: int,
) -> list[dict[str, Any]]:
    """Synchronously run vacancy fetching inside a session."""
    vacancies = []
    with make_hh_session(cookies, "https://hh.ru/") as driver:
        vacancy_ids = _collect_vacancy_ids(driver, search_queries, limit_per_query)
        for vid in vacancy_ids:
            try:
                with_retry_sync(
                    partial(_navigate, driver, f"https://hh.ru/vacancy/{vid}"),
                    attempts=3,
                    base_delay=1.0,
                    max_delay=10.0,
                    label=f"HH vacancy page {vid}",
                )
                time.sleep(1.0)
                payload = find_first_ld_json(driver.page_source)
                if payload and payload.get("@type") == "JobPosting":
                    payload["_vacancy_id"] = vid
                    payload["_url"] = f"https://hh.ru/vacancy/{vid}"
                    vacancies.append(payload)
            except Exception:  # noqa: BLE001
                pass
    return vacancies


def _navigate(driver: webdriver.Firefox, url: str) -> None:
    """Navigate the driver to ``url``."""
    driver.get(url)


def _vacancy_urls_from_page(driver: webdriver.Firefox) -> list[str]:
    """Extract unique hh.ru vacancy URLs from the current page."""
    links = driver.find_elements(By.CSS_SELECTOR, 'a[href*="/vacancy/"]')
    urls: list[str] = []
    seen: set[str] = set()
    for el in links:
        href = el.get_attribute("href") or ""
        match = re.search(r"/vacancy/(\d+)", href)
        if match:
            url = f"https://hh.ru/vacancy/{match.group(1)}"
            if url not in seen:
                seen.add(url)
                urls.append(url)
    return urls


def _collect_vacancy_ids(
    driver: webdriver.Firefox,
    search_queries: list[str],
    limit_per_query: int,
) -> list[str]:
    """Retrieve vacancy IDs for search queries using paginated search."""
    vids: list[str] = []
    seen: set[str] = set()
    for query in search_queries:
        query_count = 0
        for page in range(5):
            if query_count >= limit_per_query:
                break
            params = {
                "text": query,
                "search_field": "name",
                "area": 113,
                "page": page,
            }
            url = f"https://hh.ru/search/vacancy?{urlencode(params)}"
            try:
                with_retry_sync(
                    partial(_navigate, driver, url),
                    attempts=3,
                    base_delay=1.0,
                    max_delay=10.0,
                    label=f"HH search page {url}",
                )
                time.sleep(1.5)
                query_count = _extract_ids_from_links(
                    driver, vids, seen, query_count, limit_per_query
                )
            except Exception:  # noqa: BLE001
                break
    return vids


def _extract_ids_from_links(
    driver: webdriver.Firefox,
    vids: list[str],
    seen: set[str],
    query_count: int,
    limit: int,
) -> int:
    """Find vacancy links, extract numeric IDs, and count toward limit."""
    for url in _vacancy_urls_from_page(driver):
        if query_count >= limit:
            break
        vid = re.search(r"/vacancy/(\d+)", url)
        if vid and vid.group(1) not in seen:
            seen.add(vid.group(1))
            vids.append(vid.group(1))
            query_count += 1
    return query_count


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
