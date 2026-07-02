"""Headhunter browser-driven authentication and session manager.

Provides context manager to initialize headless Firefox with cookies
and status checks to verify session validity.
"""

from __future__ import annotations

import json
import os
from collections.abc import Generator
from contextlib import contextmanager
from pathlib import Path
from typing import Any
from urllib.parse import urlparse

from selenium import webdriver
from selenium.webdriver.common.by import By
from selenium.webdriver.firefox.options import Options
from selenium.webdriver.firefox.service import Service


def get_firefox_binary() -> str | None:
    """
    Return configured or standard Firefox path if it exists.

    Returns:
        Firefox binary absolute path or None.
    """
    path = os.getenv("FIREFOX_EXECUTABLE_PATH")
    if path and Path(path).exists():
        return path
    fallbacks = (
        "/Applications/Firefox.app/Contents/MacOS/firefox",
        "/usr/bin/firefox-esr",
        "/usr/bin/firefox",
        "/usr/local/bin/firefox",
    )
    for p in fallbacks:
        if Path(p).exists():
            return p
    return None


@contextmanager
def make_hh_session(
    cookies: list[dict[str, Any]],
    base_url: str,
    user_agent: str | None = None,
) -> Generator[webdriver.Firefox, None, None]:
    """
    Create a headless Firefox driver, load base URL, and inject cookies.

    Params:
        cookies: List of parsed cookie dictionaries.
        base_url: Base site URL.
        user_agent: Custom User-Agent header value.
    """
    options = Options()
    options.add_argument("-headless")
    if user_agent:
        options.set_preference("general.useragent.override", user_agent)
    options.set_preference("intl.accept_languages", "ru-RU,ru")
    binary = get_firefox_binary()
    if binary:
        options.binary_location = binary
    gecko = os.getenv("GECKODRIVER_PATH")
    service = Service(executable_path=gecko) if gecko else Service()
    driver = webdriver.Firefox(service=service, options=options)
    driver.set_page_load_timeout(30.0)
    try:
        _inject_cookies(driver, cookies, base_url)
        yield driver
    finally:
        driver.quit()


def _inject_cookies(
    driver: webdriver.Firefox,
    cookies: list[dict[str, Any]],
    base_url: str,
) -> None:
    """Inject cookies list into the driver after navigating to domain."""
    parsed = urlparse(base_url)
    origin = f"{parsed.scheme}://{parsed.netloc}"
    try:
        driver.get(origin)
    except Exception:  # noqa: BLE001
        driver.execute_script("window.stop();")
    for c in cookies:
        cookie: dict[str, Any] = {"name": c["name"], "value": c["value"]}
        for key in ("domain", "path", "secure"):
            if key in c:
                cookie[key] = c[key]
        expiry = c.get("expiry") or c.get("expirationDate")
        if expiry:
            cookie["expiry"] = int(expiry)
        try:
            driver.add_cookie(cookie)
        except Exception:  # noqa: BLE001
            pass


def is_unauthenticated(driver: webdriver.Firefox) -> bool:
    """
    Check if the loaded page indicates that the session is not logged in.

    Params:
        driver: Browser driver.
    Returns:
        True if unauthenticated, False otherwise.
    """
    current = driver.current_url.lower()
    if "login" in current or "auth" in current or "account" in current:
        return True
    if driver.find_elements(By.CSS_SELECTOR, 'input[type="password"]'):
        return True
    login_btn_xpath = (
        "//*[contains(translate(normalize-space(.), 'ВОЙТИ', 'войти'), 'войти')]"
        '[@role="button" or @role="link"]'
    )
    elements = driver.find_elements(By.XPATH, login_btn_xpath)
    return any(e.is_displayed() for e in elements)


def check_hh_auth(
    cookies_path: Path | None,
    target_url: str,
    cookies: list[dict[str, Any]] | None = None,
) -> tuple[bool, str]:
    """
    Load cookies, run headless Firefox, and check login status.

    Params:
        cookies_path: Path to cookies JSON file (optional).
        target_url: URL to test authentication on.
        cookies: Optional direct list of parsed cookie dictionaries.
    Returns:
        A tuple of (is_authenticated, message).
    """
    if cookies is None:
        if (
            not cookies_path
            or not cookies_path.exists()
            or cookies_path.stat().st_size == 0
        ):
            return False, "Cookies file is missing or empty."
        try:
            with cookies_path.open(encoding="utf-8") as f:
                cookies = json.load(f)
        except Exception as exc:  # noqa: BLE001
            return False, f"Failed to load cookies file: {exc}"

    try:
        with make_hh_session(cookies, target_url) as driver:
            try:
                driver.get(target_url)
            except Exception:  # noqa: BLE001
                driver.execute_script("window.stop();")
            if is_unauthenticated(driver):
                return False, "Authentication session is expired."
            return True, "Authenticated"
    except Exception as exc:  # noqa: BLE001
        return False, f"Auth check failed: {exc}"
