"""Telegram bot authentication middleware.

Interceptors to register and authorize Telegram users against the database.
"""

from __future__ import annotations

import logging
from collections.abc import Awaitable, Callable
from typing import Any

import aiosqlite
from aiogram import BaseMiddleware
from aiogram.types import Message, TelegramObject

logger = logging.getLogger(__name__)


class AuthMiddleware(BaseMiddleware):
    """Middleware to enforce user registration and approval status."""

    async def __call__(
        self,
        handler: Callable[[TelegramObject, dict[str, Any]], Awaitable[Any]],
        event: TelegramObject,
        data: dict[str, Any],
    ) -> Any:
        if not isinstance(event, Message) or not event.from_user:
            return await handler(event, data)

        telegram_id = event.from_user.id
        username = event.from_user.username or ""
        first_name = event.from_user.first_name or ""
        last_name = event.from_user.last_name or ""
        full_name = f"{first_name} {last_name}".strip() or username or str(telegram_id)

        bot = data.get("bot")
        db_path = getattr(bot, "db_path", None) if bot is not None else None
        if db_path is None:
            logger.error("db_path not found on bot instance")
            return

        async with aiosqlite.connect(db_path, timeout=5.0) as db:
            db.row_factory = aiosqlite.Row
            async with db.execute(
                "SELECT status FROM users WHERE telegram_id = ?;", (telegram_id,)
            ) as cursor:
                row = await cursor.fetchone()

            if row is None:
                # Register new user as pending
                await db.execute(
                    """
                    INSERT INTO users (
                        telegram_id, telegram_name, full_name, status, is_me
                    )
                    VALUES (?, ?, ?, 'pending', 0);
                    """,
                    (telegram_id, username, full_name),
                )
                await db.commit()
                await event.answer(
                    "Your request is pending operator approval. "
                    f"(Telegram ID: {telegram_id})"
                )
                return

            status = row["status"]
            if status == "pending":
                await event.answer(
                    "Your request is pending operator approval. "
                    f"(Telegram ID: {telegram_id})"
                )
                return

            if status == "blocked":
                # Silently ignore blocked users
                return

        return await handler(event, data)
