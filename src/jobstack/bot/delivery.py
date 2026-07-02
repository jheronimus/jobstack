"""Telegram bot digest delivery module.

Dispatches compiled and validated daily digests matching docs/DIGEST.md to users.
"""

from __future__ import annotations

import logging
from typing import Any

from aiogram import Bot

from jobstack.digest.create import assemble_digest
from jobstack.digest.validate import validate_digest

logger = logging.getLogger(__name__)


async def send_digest(
    bot: Bot,
    telegram_id: int,
    ads: list[dict[str, Any]],
    classifications: list[dict[str, Any]],
) -> str:
    """Format, validate, and deliver the daily digest to the user.

    Params:
        bot: Bot client instance.
        telegram_id: Recipient Telegram ID.
        ads: List of raw/normalized ad dictionaries from DB.
        classifications: List of classification choices matching ads.
    """
    message, omitted = assemble_digest(ads, classifications)
    validate_digest(message)
    logger.info("Digest compiled omitted_for_size=%s", len(omitted))
    await bot.send_message(
        chat_id=telegram_id,
        text=message,
        parse_mode="HTML",
        disable_web_page_preview=True,
    )
    return message
