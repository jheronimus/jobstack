"""Telegram bot setup and configuration command handlers.

Handles setting custom prompts.
"""

from __future__ import annotations

import html
import logging
from pathlib import Path

import aiosqlite
from aiogram import Router
from aiogram.filters import Command
from aiogram.fsm.context import FSMContext
from aiogram.fsm.state import State, StatesGroup
from aiogram.types import Message

logger = logging.getLogger(__name__)

router = Router()


class BotSetupStates(StatesGroup):
    """FSM states for bot settings collection."""

    waiting_for_prompt = State()


def _db_path(message: Message) -> Path:
    """Return the database path injected by the bot lifecycle."""
    bot = message.bot
    if bot is None:
        raise RuntimeError("Bot instance is not available.")
    db_path = getattr(bot, "db_path", None)
    if db_path is None:
        raise RuntimeError("db_path not found on bot instance.")
    return db_path


@router.message(Command("start"))
async def cmd_start(message: Message) -> None:
    """Handle /start command."""
    await message.answer(
        "👋 Welcome to Jobstack!\n\n"
        "You are authorized. Use the following commands to configure your feed:\n"
        "• /custom_prompt - View or update your custom filter prompt\n"
        "• /help - Display this help message"
    )


@router.message(Command("help"))
async def cmd_help(message: Message) -> None:
    """Handle /help command."""
    await message.answer(
        "🛠 Available commands:\n"
        "• /custom_prompt - View or update your custom filter prompt\n"
        "• /help - Display this help message"
    )


@router.message(Command("custom_prompt"))
async def cmd_custom_prompt(message: Message, state: FSMContext) -> None:
    """Handle /custom_prompt command."""
    telegram_id = message.from_user.id if message.from_user else 0
    db_path = _db_path(message)
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT custom_prompt FROM user_prefs WHERE telegram_id = ?;",
            (telegram_id,),
        ) as cursor:
            row = await cursor.fetchone()

    current_prompt = row["custom_prompt"] if row else ""
    await state.set_state(BotSetupStates.waiting_for_prompt)
    await message.answer(
        f"✍️ <b>Current custom prompt append:</b>\n\n"
        f"<code>{html.escape(current_prompt or '(None)')}</code>\n\n"
        f"Please enter the new prompt text to append, or send /cancel to cancel."
    )


@router.message(BotSetupStates.waiting_for_prompt)
async def process_custom_prompt(message: Message, state: FSMContext) -> None:
    """Process prompt text entered by the user."""
    if message.text == "/cancel":
        await state.clear()
        await message.answer("Cancelled.")
        return

    new_prompt = (message.text or "").strip()
    telegram_id = message.from_user.id if message.from_user else 0
    db_path = _db_path(message)

    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        await db.execute(
            """
            INSERT INTO user_prefs (telegram_id, custom_prompt)
            VALUES (?, ?)
            ON CONFLICT(telegram_id)
            DO UPDATE SET custom_prompt = excluded.custom_prompt;
            """,
            (telegram_id, new_prompt),
        )
        await db.commit()

    await state.clear()
    await message.answer("✅ Custom prompt updated successfully!")
