"""Telegram Bot lifecycle helpers."""

from __future__ import annotations

import asyncio
import logging
from pathlib import Path
from typing import TYPE_CHECKING, Any

from fastapi import FastAPI

from jobstack.settings import TELEGRAM_BOT_TOKEN

if TYPE_CHECKING:
    from aiogram import Bot

logger = logging.getLogger(__name__)

_bot: Any = None  # aiogram.Bot once started


def get_bot() -> "Bot":
    """Return the running Bot instance; raise if not started."""
    if _bot is None:
        raise RuntimeError("Telegram Bot is not running.")
    return _bot


async def start_bot_task(
    app: FastAPI,
    db_path: Path,
) -> asyncio.Task[None] | None:
    """Create and return the Telegram Bot polling task if configured."""
    global _bot  # module-level singleton set once at startup
    if not TELEGRAM_BOT_TOKEN:
        return None
    from aiogram import Bot, Dispatcher

    from jobstack.bot.auth import AuthMiddleware
    from jobstack.bot.setup import router as bot_router

    bot = Bot(token=TELEGRAM_BOT_TOKEN)
    bot.db_path = db_path  # type: ignore[attr-defined]
    dp = Dispatcher()
    dp.message.middleware(AuthMiddleware())
    dp.include_router(bot_router)
    _bot = bot
    app.state.bot = bot

    async def run_bot() -> None:
        try:
            # handle_signals=False keeps SIGTERM/SIGINT owned by uvicorn.
            # aiogram's default handler would shadow uvicorn's, so a SIGTERM
            # would stop polling but never trigger graceful shutdown, and
            # docker would escalate to SIGKILL after its stop grace.
            await dp.start_polling(bot, handle_signals=False)
        except Exception as exc:  # noqa: BLE001
            logger.error("Telegram Bot polling failed: %s", exc)

    task = asyncio.create_task(run_bot())
    logger.info("Telegram Bot started concurrently.")
    return task
