"""Status checks for external integrations (AI gateway and Telegram client)."""

from __future__ import annotations

import logging
import time
from typing import Any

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
    """Check Headhunter cookie validity from expiry dates.

    HH sessions last weeks; the auth-critical cookies (`hhuid`,
    `hhtoken`, `hhul`) carry ``expirationDate`` fields that are
    accurate enough for a dashboard status check without launching a
    browser or making an external HTTP request.
    """
    if not cookies:
        return False, "No Headhunter cookies provided."
    now = time.time()
    auth_keys = frozenset({"hhuid", "hhtoken", "hhul"})
    for c in cookies:
        if c.get("name") in auth_keys:
            exp = c.get("expirationDate")
            if exp is not None and exp > now:
                return True, "Authenticated"
    return False, "Headhunter cookies are missing or expired."
