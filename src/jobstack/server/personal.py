"""Selected-user boundary for personal settings and HH access."""

from __future__ import annotations

import json
import logging
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import aiosqlite
from fastapi import APIRouter, Form, HTTPException, Request
from fastapi.responses import HTMLResponse, RedirectResponse
from fastapi.templating import Jinja2Templates

logger = logging.getLogger(__name__)

router = APIRouter()

TEMPLATES_DIR = Path(__file__).parent / "templates"
templates = Jinja2Templates(directory=str(TEMPLATES_DIR))


@dataclass(frozen=True)
class PersonalUser:
    """Snapshot of the currently selected personal user."""

    telegram_id: int
    telegram_name: str | None
    full_name: str | None
    custom_prompt: str


async def _approved_me_rows(db_path: Path) -> list[aiosqlite.Row]:
    """Return all approved users designated as me."""
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            """
            SELECT u.telegram_id, u.telegram_name, u.full_name,
                   p.custom_prompt
            FROM users u
            LEFT JOIN user_prefs p ON u.telegram_id = p.telegram_id
            WHERE u.is_me = 1 AND u.status = 'approved';
            """
        ) as cursor:
            rows = await cursor.fetchall()
    return list(rows)


def _personal_values(row: aiosqlite.Row) -> dict[str, Any]:
    """Build keyword arguments for PersonalUser from a database row."""
    return {
        "telegram_id": int(row["telegram_id"]),
        "telegram_name": row["telegram_name"],
        "full_name": row["full_name"],
        "custom_prompt": row["custom_prompt"] or "",
    }


async def _user_row(db_path: Path, telegram_id: int) -> aiosqlite.Row | None:
    """Return a single user row joined with preferences."""
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            """
            SELECT u.telegram_id, u.telegram_name, u.full_name,
                   p.custom_prompt
            FROM users u
            LEFT JOIN user_prefs p ON u.telegram_id = p.telegram_id
            WHERE u.telegram_id = ?;
            """,
            (telegram_id,),
        ) as cursor:
            row = await cursor.fetchone()
    return row


async def get_personal_user_by_id(
    telegram_id: int,
    db_path: Path,
) -> PersonalUser:
    """Return a personal user snapshot by Telegram ID."""
    row = await _user_row(db_path, telegram_id)
    if row is None:
        raise ValueError(f"User {telegram_id} not found.")
    return PersonalUser(**_personal_values(row))


async def get_me_user(db_path: Path) -> PersonalUser:
    """Return the sole approved me user snapshot."""
    rows = await _approved_me_rows(db_path)
    if len(rows) != 1:
        raise ValueError(f"Expected one approved me user; found {len(rows)}.")
    return PersonalUser(**_personal_values(rows[0]))


async def get_optional_me_user(db_path: Path) -> PersonalUser | None:
    """Return the me user snapshot or None when none is selected."""
    rows = await _approved_me_rows(db_path)
    if not rows:
        return None
    if len(rows) > 1:
        raise ValueError(f"Expected one approved me user; found {len(rows)}.")
    return PersonalUser(**_personal_values(rows[0]))


async def _hh_cookie_json(user_id: int, db_path: Path) -> str:
    """Return raw HH cookie JSON for a user; raise if missing."""
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT cookies_json FROM hh_sessions WHERE telegram_id = ?;",
            (user_id,),
        ) as cursor:
            row = await cursor.fetchone()
    if row is None:
        raise ValueError("No Headhunter cookies set.")
    return str(row["cookies_json"])


async def get_hh_cookies(user_id: int, db_path: Path) -> list[dict[str, Any]]:
    """Return parsed HH cookies for a user."""
    raw = await _hh_cookie_json(user_id, db_path)
    cookies = json.loads(raw)
    if not isinstance(cookies, list):
        raise ValueError("Stored HH cookies must be a JSON list.")
    return cookies


async def update_current_me_preferences(
    telegram_id: int,
    custom_prompt: str,
    db_path: Path,
) -> None:
    """Upsert preferences for the current me user; reject stale submissions."""
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT telegram_id FROM users WHERE is_me = 1 AND status = 'approved';"
        ) as cursor:
            current = await cursor.fetchone()
        if current is None or int(current[0]) != telegram_id:
            raise HTTPException(
                status_code=409,
                detail="Selected user changed; please reload and try again.",
            )
        await db.execute(
            """
            INSERT INTO user_prefs (telegram_id, custom_prompt)
            VALUES (?, ?)
            ON CONFLICT(telegram_id) DO UPDATE SET
                custom_prompt = excluded.custom_prompt;
            """,
            (
                telegram_id,
                custom_prompt,
            ),
        )
        await db.commit()


@router.get("/admin/personal", response_class=HTMLResponse)
async def personal_page(request: Request) -> HTMLResponse:
    """Render the Personal settings page for the current me user."""
    db_path = request.app.state.db_path
    user = await get_optional_me_user(db_path)
    if user is None:
        raise HTTPException(404, "No approved me user.")
    return templates.TemplateResponse(
        request=request,
        name="personal.html",
        context={"me_user": user, "active_tab": "personal"},
    )


@router.post("/admin/personal")
async def save_personal(
    request: Request,
    telegram_id: int = Form(...),
    custom_prompt: str = Form(""),
) -> RedirectResponse:
    """Save personal preferences for the current me user."""
    db_path = request.app.state.db_path
    await update_current_me_preferences(telegram_id, custom_prompt.strip(), db_path)
    return RedirectResponse(
        f"{request.scope.get('root_path', '')}/admin/personal", status_code=303
    )
