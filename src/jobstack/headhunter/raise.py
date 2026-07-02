"""Headhunter resume update automation.

Provides functionality to locate and click 'Поднять в поиске' buttons
on the candidate's CV listings page.
"""

from __future__ import annotations

import asyncio
import json
import time
from pathlib import Path
from typing import Any

from selenium import webdriver
from selenium.webdriver.common.by import By

from jobstack.headhunter.auth import is_unauthenticated, make_hh_session


async def raise_resumes(
    cookies_path: Path | None,
    target_url: str = "https://hh.ru/applicant/my_resumes",
    raise_window_minutes: int = 30,
    retry_delay_seconds: int = 60,
    cookies: list[dict[str, Any]] | None = None,
) -> int:
    """
    Run the CV raise process in a background thread.

    Params:
        cookies_path: Path to the cookies JSON file (optional).
        target_url: The candidate resumes page.
        raise_window_minutes: Timeout window in minutes.
        retry_delay_seconds: Wait delay before retrying.
        cookies: Optional list of parsed cookie dictionaries.
    Returns:
        Count of successfully clicked updates.
    """
    if cookies is None:
        if not cookies_path:
            raise ValueError("Either cookies or cookies_path must be provided.")
        with cookies_path.open(encoding="utf-8") as f:
            cookies = json.load(f)
    return await asyncio.to_thread(
        _raise_resumes_sync,
        cookies,
        target_url,
        raise_window_minutes,
        retry_delay_seconds,
    )


def _raise_resumes_sync(
    cookies: list[dict[str, Any]],
    target_url: str,
    raise_window_minutes: int,
    retry_delay_seconds: int,
) -> int:
    """Synchronous CV raise driver execution."""
    with make_hh_session(cookies, target_url) as driver:
        try:
            driver.get(target_url)
        except Exception:  # noqa: BLE001
            driver.execute_script("window.stop();")
        time.sleep(2)
        if is_unauthenticated(driver):
            raise RuntimeError("Not authenticated on Headhunter.")
        return _click_buttons(driver, raise_window_minutes, retry_delay_seconds)


def _click_buttons(
    driver: webdriver.Firefox,
    window_minutes: int,
    retry_delay: int,
) -> int:
    """Iterate and click actionable raise buttons within the time window."""
    start = time.monotonic()
    clicked = 0
    stuck: set[str] = set()
    limit = window_minutes * 60
    while limit == 0 or (time.monotonic() - start) < limit:
        buttons = _find_buttons(driver, stuck)
        if not buttons:
            break
        btn = buttons[0]
        key = _button_key(btn)
        if _click_and_verify(driver, btn, key, retry_delay):
            clicked += 1
        else:
            stuck.add(key)
    return clicked


def _find_buttons(driver: webdriver.Firefox, stuck: set[str]) -> list[Any]:
    """Find all visible and enabled resume update buttons."""
    xpaths = (
        '//*[contains(@data-qa, "resume-update-button")]',
        '//button[normalize-space(.)="Поднять в поиске"]',
    )
    found = []
    for xpath in xpaths:
        for el in driver.find_elements(By.XPATH, xpath):
            if el.is_displayed() and el.is_enabled():
                key = _button_key(el)
                if key not in stuck:
                    found.append(el)
    return found


def _button_key(element: Any) -> str:
    """Resolve a unique stable key for a resume button element."""
    try:
        resume = element.find_element(By.XPATH, './ancestor::*[@data-qa="resume"][1]')
        qa_id = resume.get_attribute("data-qa-id")
        if qa_id:
            return f"resume:{qa_id}"
    except Exception:  # noqa: BLE001
        pass
    return f"element:{id(element)}"


def _click_and_verify(
    driver: webdriver.Firefox,
    btn: Any,
    key: str,
    retry_delay: int,
) -> bool:
    """Attempt clicking the button, fallback to scroll + retry if failed."""
    _ = retry_delay  # unused currently, click state settles using sleep
    _ = key
    try:
        btn.click()
        time.sleep(1.5)
        return True
    except Exception:  # noqa: BLE001
        try:
            driver.execute_script(
                "arguments[0].scrollIntoView({block: 'center'});", btn
            )
            time.sleep(0.5)
            btn.click()
            time.sleep(1.5)
            return True
        except Exception:  # noqa: BLE001
            return False
