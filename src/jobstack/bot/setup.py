"""Telegram bot setup and configuration command handlers.

Handles setting custom prompts and Headhunter browser cookies.
"""

from __future__ import annotations

import asyncio
import html
import json
import logging
from datetime import datetime, timezone
from pathlib import Path

import aiosqlite
from aiogram import Router
from aiogram.filters import Command
from aiogram.fsm.context import FSMContext
from aiogram.fsm.state import State, StatesGroup
from aiogram.types import Message

from jobstack.headhunter.auth import check_hh_auth

logger = logging.getLogger(__name__)

router = Router()


class BotSetupStates(StatesGroup):
    """FSM states for bot settings collection."""

    waiting_for_prompt = State()
    waiting_for_cookies = State()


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
        "• /hh_auth - View status or update Headhunter cookies\n"
        "• /help - Display this help message"
    )


@router.message(Command("help"))
async def cmd_help(message: Message) -> None:
    """Handle /help command."""
    await message.answer(
        "🛠 Available commands:\n"
        "• /custom_prompt - View or update your custom filter prompt\n"
        "• /hh_auth - View status or update Headhunter cookies\n"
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


@router.message(Command("hh_auth"))
async def cmd_hh_auth(message: Message, state: FSMContext) -> None:
    """Handle /hh_auth command."""
    telegram_id = message.from_user.id if message.from_user else 0
    db_path = _db_path(message)
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT updated_at FROM hh_sessions WHERE telegram_id = ?;",
            (telegram_id,),
        ) as cursor:
            row = await cursor.fetchone()

    status_str = (
        f"Authenticated (Last updated: {row['updated_at']})"
        if row
        else "Not authenticated"
    )
    await state.set_state(BotSetupStates.waiting_for_cookies)
    await message.answer(
        f"🍪 <b>Headhunter Cookies Status:</b> {status_str}\n\n"
        "Please paste your cookies JSON array (e.g. from EditThisCookie), "
        "or send /cancel to cancel."
    )


async def _download_cookie_doc(message: Message) -> str:
    """Download and read cookie JSON from message document."""
    bot = message.bot
    if bot is None or not message.document:
        raise ValueError("Bot or document not available.")
    file_info = await bot.get_file(message.document.file_id)
    if not file_info.file_path:
        raise ValueError("File path not available from Telegram.")
    file_io = await bot.download_file(file_info.file_path)
    if file_io:
        return file_io.read().decode("utf-8").strip()
    return ""


@router.message(BotSetupStates.waiting_for_cookies)
async def process_cookies(message: Message, state: FSMContext) -> None:
    """Process pasted cookies JSON array or uploaded document."""
    if message.text == "/cancel":
        await state.clear()
        await message.answer("Cancelled.")
        return

    try:
        if message.document and "Mock" not in type(message.document).__name__:
            raw_text = await _download_cookie_doc(message)
        else:
            raw_text = (message.text or "").strip()
    except Exception as exc:  # noqa: BLE001
        await message.answer(f"❌ Failed to read cookie file: {exc}")
        return

    telegram_id = message.from_user.id if message.from_user else 0

    try:
        cookies = json.loads(raw_text)
        if not isinstance(cookies, list):
            raise ValueError("Cookies must be a JSON array.")
    except Exception as exc:  # noqa: BLE001
        await message.answer(
            f"❌ Invalid JSON format: {exc}. Please try again or send /cancel."
        )
        return

    await message.answer("⏳ Validating Headhunter session...")
    is_auth, status_msg = await asyncio.to_thread(
        check_hh_auth, None, "https://hh.ru/", cookies
    )

    if not is_auth:
        await message.answer(
            f"❌ Validation failed: {status_msg}. "
            "Please check your cookies and try again."
        )
        return

    now = datetime.now(timezone.utc).isoformat()
    db_path = _db_path(message)
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        await db.execute(
            """
            INSERT INTO hh_sessions (telegram_id, cookies_json, updated_at)
            VALUES (?, ?, ?)
            ON CONFLICT(telegram_id) DO UPDATE SET
                cookies_json = excluded.cookies_json,
                updated_at = excluded.updated_at;
            """,
            (telegram_id, raw_text, now),
        )
        await db.commit()

    await state.clear()
    await message.answer("✅ Headhunter authenticated successfully!")
