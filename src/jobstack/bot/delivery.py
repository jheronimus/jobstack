"""Telegram bot digest delivery module.

Dispatches compiled and validated daily digests matching docs/DIGEST.md to users.
"""

from __future__ import annotations

import logging
from typing import Any

from aiogram import Bot

from jobstack.digest.create import assemble_digest_messages, create_fallback_digest
from jobstack.digest.validate import DigestValidationError, validate_digest

logger = logging.getLogger(__name__)


async def send_digest(
    bot: Bot,
    telegram_id: int,
    ads: list[dict[str, Any]],
    classifications: list[dict[str, Any]],
) -> None:
    """Format, validate, and deliver the daily digest to the user.

    Params:
        bot: Bot client instance.
        telegram_id: Recipient Telegram ID.
        ads: List of raw/normalized ad dictionaries from DB.
        classifications: List of classification choices matching ads.
    """
    messages: list[str] = []
    try:
        messages = assemble_digest_messages(ads, classifications)
        validate_digest(messages)
    except DigestValidationError as exc:
        logger.warning(
            "Digest validation failed, falling back to all ads as fallback entries: %s",
            exc,
        )
        messages = create_fallback_digest(ads)
        try:
            validate_digest(messages)
        except DigestValidationError as inner_exc:
            logger.error("Fallback digest validation failed: %s", inner_exc)
            # Proceed anyway if we must, but the fallback should always be valid.

    for text in messages:
        await bot.send_message(
            chat_id=telegram_id,
            text=text,
            parse_mode="HTML",
            disable_web_page_preview=True,
        )
