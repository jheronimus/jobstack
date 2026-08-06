"""Status checks for external integrations (AI gateway and Telegram client)."""

from __future__ import annotations

import logging
import time
import urllib.error
import urllib.request
from typing import Any

import anyio

from jobstack.agent.prompt import execute_prompt
from jobstack.settings import (
    TELEGRAM_API_HASH,
    TELEGRAM_API_ID,
)
from jobstack.telegram.client import get_shared_client

logger = logging.getLogger(__name__)


async def check_ai_accessible(
    api_key: str,
    base_url: str,
    model: str,
) -> tuple[bool, str]:
    """
    Check if the AI endpoint is accessible and responds to requests.

    Params:
        api_key: OpenAI API key.
        base_url: OpenAI-compatible base URL.
        model: Model name.

    Returns:
        A tuple of (is_accessible, message/error details).
    """
    if not api_key:
        return False, "API Key is empty."
    try:
        await execute_prompt(
            api_key=api_key,
            base_url=base_url,
            model=model,
            system_prompt="You are a status checker. Respond with 'OK'.",
            user_content="ping",
            timeout=5.0,
        )
        return True, "Accessible"
    except Exception as exc:  # noqa: BLE001
        logger.warning("AI accessibility check failed: %s", exc)
        return False, str(exc)


async def check_telegram_authenticated() -> tuple[bool, str]:
    """
    Check if the shared Telegram Telethon client is authorized and ready.

    Uses the single application-wide Telethon client to avoid opening the
    session database from multiple concurrent clients (which raises
    "database is locked").

    Returns:
        A tuple of (is_authenticated, message/error details).
    """
    if not TELEGRAM_API_ID or not TELEGRAM_API_HASH:
        return False, "Telegram API ID/Hash are not configured in environment."
    client = get_shared_client()
    if client is None:
        return False, "Telegram client is not connected."
    try:
        authorized = await client.is_user_authorized()
        if authorized:
            return True, "Authenticated"
        return False, "Authorized session not found."
    except Exception as exc:  # noqa: BLE001
        logger.warning("Telegram authentication check failed: %s", exc)
        return False, f"Telegram client connection error: {exc}"


async def check_hh_authenticated(
    cookies: list[dict[str, Any]] | None,
) -> tuple[bool, str]:
    """Verify Headhunter cookies and reachability without a browser.

    Checks cookie expiry first (instant), then validates that the
    cookies can reach HH.ru with a lightweight HTTP request (~1 s).
    The scheduled HH jobs provide the deep browser-level validation.
    """
    if not cookies:
        return False, "No Headhunter cookies provided."

    now = time.time()
    auth_keys = frozenset({"hhuid", "hhtoken", "hhul"})
    has_auth = any(
        c.get("name") in auth_keys
        and isinstance(c.get("expirationDate"), (int, float))
        and c["expirationDate"] > now
        for c in cookies
    )
    if not has_auth:
        return False, "Headhunter cookies are missing or expired."

    cookie_str = "; ".join(f"{c['name']}={c['value']}" for c in cookies)
    try:
        await anyio.to_thread.run_sync(lambda: _hh_http_check(cookie_str, timeout=5))
    except OSError:
        return False, "Headhunter cookies are valid, but hh.ru is unreachable."

    return True, "Authenticated"


def _hh_http_check(cookie_str: str, *, timeout: float) -> None:
    """Issue a lightweight GET to hh.ru with the session cookies."""
    req = urllib.request.Request(
        "https://hh.ru/",
        headers={
            "Cookie": cookie_str,
            "User-Agent": (
                "Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0"
            ),
        },
    )
    urllib.request.urlopen(req, timeout=timeout).close()
