"""Headhunter activity simulation.

Provides functionality to visit random vacancy pages to maintain
the applicant activity score at 100% and bypass anti-bot protections.
"""

from __future__ import annotations

import asyncio
import json
import math
import random
import re
import sqlite3
import time
from pathlib import Path
from typing import Any
from urllib.parse import urlencode

from selenium import webdriver
from selenium.webdriver.common.by import By

from jobstack.headhunter.auth import is_unauthenticated, make_hh_session


async def run_activity(
    conn: sqlite3.Connection,
    cookies_path: Path | None,
    max_visits: int = 100,
    target_percent: int = 100,
    spread_minutes: int = 60,
    search_queries: list[str] | None = None,
    cookies: list[dict[str, Any]] | None = None,
) -> int:
    """
    Run activity simulation in a background thread.

    Params:
        conn: SQLite connection.
        cookies_path: Path to Headhunter cookies JSON (optional).
        max_visits: Maximum pages to visit in this run.
        target_percent: Target activity percentage to reach.
        spread_minutes: Time window in minutes to spread visits.
        search_queries: Search phrases to harvest live URLs.
        cookies: Optional list of parsed cookie dictionaries.
    Returns:
        Number of vacancy pages visited.
    """
    urls = get_recent_hh_urls(conn, max_visits)
    if cookies is None:
        if not cookies_path:
            raise ValueError("Either cookies or cookies_path must be provided.")
        with cookies_path.open(encoding="utf-8") as f:
            cookies = json.load(f)
    queries = search_queries or ["product manager", "project manager", "marketing"]
    return await asyncio.to_thread(
        _run_activity_sync,
        urls,
        cookies,
        max_visits,
        target_percent,
        spread_minutes,
        queries,
    )


def _run_activity_sync(
    stored_urls: list[str],
    cookies: list[dict[str, Any]],
    max_visits: int,
    target_percent: int,
    spread_minutes: int,
    search_queries: list[str],
) -> int:
    """Synchronous activity runner loop."""
    with make_hh_session(cookies, "https://hh.ru/") as driver:
        try:
            driver.get("https://hh.ru/")
        except Exception:  # noqa: BLE001
            driver.execute_script("window.stop();")
        time.sleep(2)
        if is_unauthenticated(driver):
            raise RuntimeError("Not authenticated on Headhunter.")
        current = _read_activity_percent(driver)
        if current >= target_percent:
            return 0
        needed = math.ceil((target_percent - current) / 2)
        limit = min(max_visits, needed + 10)
        urls = stored_urls
        if len(urls) < limit:
            live = harvest_live_urls(driver, search_queries, limit)
            urls = list(dict.fromkeys(urls + live))
        if not urls:
            raise RuntimeError("No vacancy URLs available to visit.")
        return _visit_urls(driver, urls[:limit], target_percent, spread_minutes)


def _visit_urls(
    driver: webdriver.Firefox,
    urls: list[str],
    target_percent: int,
    spread_minutes: int,
) -> int:
    """Visit the target URLs using a spread delay schedule."""
    delays = build_visit_schedule(len(urls), spread_minutes)
    visited = 0
    for i, url in enumerate(urls):
        delay = delays[i] if i < len(delays) else 0.0
        if delay > 0:
            time.sleep(delay)
        try:
            driver.get(url)
            time.sleep(1.5)
            visited += 1
            driver.get("https://hh.ru/")
            time.sleep(1.5)
            current = _read_activity_percent(driver)
            if current >= target_percent:
                break
        except Exception:  # noqa: BLE001
            pass
    return visited


def parse_activity_percent(text: str) -> int:
    """Parse activity percentage integer from card text content."""
    match = re.search(r"Ваша\s+активность\s+(\d{1,3})\s*%", text)
    if not match:
        raise ValueError("Could not find activity score in card text")
    return min(100, max(0, int(match.group(1))))


def _read_activity_percent(driver: webdriver.Firefox) -> int:
    """Read the current HH activity percent from main page card."""
    try:
        card = driver.find_element(By.CSS_SELECTOR, '[data-qa="activity-card"]')
        return parse_activity_percent(card.text)
    except Exception:  # noqa: BLE001
        return 0


def harvest_live_urls(
    driver: webdriver.Firefox,
    search_queries: list[str],
    count_needed: int,
) -> list[str]:
    """Scrape search results page to get unique vacancy links using Selenium."""
    urls: list[str] = []
    seen: set[str] = set()
    for query in search_queries:
        if len(urls) >= count_needed:
            break
        for page in range(5):
            if len(urls) >= count_needed:
                break
            params = {
                "text": query,
                "search_field": "name",
                "area": 113,
                "page": page,
            }
            search_url = f"https://hh.ru/search/vacancy?{urlencode(params)}"
            try:
                driver.get(search_url)
                time.sleep(2)
                _scrape_page_links(driver, urls, seen)
            except Exception:  # noqa: BLE001
                break
    return urls


def _scrape_page_links(
    driver: webdriver.Firefox,
    urls: list[str],
    seen: set[str],
) -> None:
    """Extract valid vacancy URLs from the current page DOM."""
    links = driver.find_elements(By.CSS_SELECTOR, 'a[href*="/vacancy/"]')
    for el in links:
        href = el.get_attribute("href") or ""
        match = re.search(r"/vacancy/(\d+)", href)
        if match:
            v_url = f"https://hh.ru/vacancy/{match.group(1)}"
            if v_url not in seen:
                seen.add(v_url)
                urls.append(v_url)


def get_recent_hh_urls(conn: sqlite3.Connection, limit: int) -> list[str]:
    """Retrieve recent Headhunter vacancy URLs from database."""
    query = """
    SELECT url FROM ads
    WHERE source = 'hh' AND url IS NOT NULL
    ORDER BY published_at DESC
    LIMIT ?
    """
    cursor = conn.cursor()
    cursor.execute(query, (limit,))
    return [row[0] for row in cursor.fetchall()]


def build_visit_schedule(count: int, spread_minutes: int) -> list[float]:
    """Generate inter-visit delay seconds fitting the spread window."""
    if count <= 1 or spread_minutes <= 0:
        return [0.0] * count
    window_sec = spread_minutes * 60
    offsets = sorted(random.uniform(0, window_sec) for _ in range(count))
    delays = []
    for i, offset in enumerate(offsets):
        delays.append(offset if i == 0 else offset - offsets[i - 1])
    return delays
