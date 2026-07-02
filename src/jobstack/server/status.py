"""Status checks for external integrations (AI gateway and Telegram client)."""

from __future__ import annotations

import asyncio
import logging
from typing import Any

from telethon import TelegramClient

from jobstack.agent.prompt import execute_prompt
from jobstack.headhunter.auth import check_hh_auth
from jobstack.settings import (
    TELEGRAM_API_HASH,
    TELEGRAM_API_ID,
    TELEGRAM_SESSION_PATH,
)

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
    Check if the Telegram Telethon client is authorized and ready.

    Returns:
        A tuple of (is_authenticated, message/error details).
    """
    if not TELEGRAM_API_ID or not TELEGRAM_API_HASH:
        return False, "Telegram API ID/Hash are not configured in environment."
    try:
        client = TelegramClient(
            str(TELEGRAM_SESSION_PATH),
            TELEGRAM_API_ID,
            TELEGRAM_API_HASH,
        )
        await client.connect()
        try:
            authorized = await client.is_user_authorized()
            if authorized:
                return True, "Authenticated"
            return False, "Authorized session not found."
        finally:
            await client.disconnect()
    except Exception as exc:  # noqa: BLE001
        logger.warning("Telegram authentication check failed: %s", exc)
        return False, f"Telegram client connection error: {exc}"


async def check_hh_authenticated(
    cookies: list[dict[str, Any]] | None,
) -> tuple[bool, str]:
    """
    Check if the Headhunter cookies are authorized and session is valid.

    Params:
        cookies: Parsed Headhunter cookie list.

    Returns:
        A tuple of (is_authenticated, message/error details).
    """
    if cookies is None:
        return False, "No Headhunter cookies provided."
    try:
        return await asyncio.to_thread(check_hh_auth, None, "https://hh.ru/", cookies)
    except Exception as exc:  # noqa: BLE001
        logger.warning("HH authentication check failed: %s", exc)
        return False, str(exc)
