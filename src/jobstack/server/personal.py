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

from jobstack.settings import DB_PATH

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
    hh_search_queries: list[str]


async def _approved_me_rows() -> list[aiosqlite.Row]:
    """Return all approved users designated as me."""
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            """
            SELECT u.telegram_id, u.telegram_name, u.full_name,
                   p.custom_prompt, p.hh_search_queries_json
            FROM users u
            LEFT JOIN user_prefs p ON u.telegram_id = p.telegram_id
            WHERE u.is_me = 1 AND u.status = 'approved';
            """
        ) as cursor:
            rows = await cursor.fetchall()
    return list(rows)


def _personal_values(row: aiosqlite.Row, queries: list[str]) -> dict[str, Any]:
    """Build keyword arguments for PersonalUser from a database row."""
    return {
        "telegram_id": int(row["telegram_id"]),
        "telegram_name": row["telegram_name"],
        "full_name": row["full_name"],
        "custom_prompt": row["custom_prompt"] or "",
        "hh_search_queries": queries,
    }


def _parse_queries(raw: str | None) -> list[str]:
    """Parse and validate stored HH search query JSON."""
    queries = json.loads(raw or "[]")
    if not isinstance(queries, list) or not all(
        isinstance(query, str) and query.strip() for query in queries
    ):
        raise ValueError("Stored HH search queries must be non-empty strings.")
    return queries


async def _user_row(telegram_id: int) -> aiosqlite.Row | None:
    """Return a single user row joined with preferences."""
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            """
            SELECT u.telegram_id, u.telegram_name, u.full_name,
                   p.custom_prompt, p.hh_search_queries_json
            FROM users u
            LEFT JOIN user_prefs p ON u.telegram_id = p.telegram_id
            WHERE u.telegram_id = ?;
            """,
            (telegram_id,),
        ) as cursor:
            row = await cursor.fetchone()
    return row


async def get_personal_user_by_id(telegram_id: int) -> PersonalUser:
    """Return a personal user snapshot by Telegram ID."""
    row = await _user_row(telegram_id)
    if row is None:
        raise ValueError(f"User {telegram_id} not found.")
    queries = _parse_queries(row["hh_search_queries_json"])
    return PersonalUser(**_personal_values(row, queries))


async def get_me_user() -> PersonalUser:
    """Return the sole approved me user snapshot."""
    rows = await _approved_me_rows()
    if len(rows) != 1:
        raise ValueError(f"Expected one approved me user; found {len(rows)}.")
    queries = _parse_queries(rows[0]["hh_search_queries_json"])
    return PersonalUser(**_personal_values(rows[0], queries))


async def get_optional_me_user() -> PersonalUser | None:
    """Return the me user snapshot or None when none is selected."""
    rows = await _approved_me_rows()
    if not rows:
        return None
    if len(rows) > 1:
        raise ValueError(f"Expected one approved me user; found {len(rows)}.")
    queries = _parse_queries(rows[0]["hh_search_queries_json"])
    return PersonalUser(**_personal_values(rows[0], queries))


async def _hh_cookie_json(user_id: int) -> str:
    """Return raw HH cookie JSON for a user; raise if missing."""
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT cookies_json FROM hh_sessions WHERE telegram_id = ?;",
            (user_id,),
        ) as cursor:
            row = await cursor.fetchone()
    if row is None:
        raise ValueError("No Headhunter cookies set.")
    return str(row["cookies_json"])


async def get_hh_cookies(user_id: int) -> list[dict[str, Any]]:
    """Return parsed HH cookies for a user."""
    raw = await _hh_cookie_json(user_id)
    cookies = json.loads(raw)
    if not isinstance(cookies, list):
        raise ValueError("Stored HH cookies must be a JSON list.")
    return cookies


async def update_current_me_preferences(
    telegram_id: int,
    custom_prompt: str,
    hh_search_queries: list[str],
) -> None:
    """Upsert preferences for the current me user; reject stale submissions."""
    async with aiosqlite.connect(DB_PATH) as db:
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
            INSERT INTO user_prefs (telegram_id, custom_prompt, hh_search_queries_json)
            VALUES (?, ?, ?)
            ON CONFLICT(telegram_id) DO UPDATE SET
                custom_prompt = excluded.custom_prompt,
                hh_search_queries_json = excluded.hh_search_queries_json;
            """,
            (
                telegram_id,
                custom_prompt,
                json.dumps(hh_search_queries, ensure_ascii=False),
            ),
        )
        await db.commit()


@router.get("/admin/personal", response_class=HTMLResponse)
async def personal_page(request: Request) -> HTMLResponse:
    """Render the Personal settings page for the current me user."""
    user = await get_optional_me_user()
    if user is None:
        raise HTTPException(404, "No approved me user.")
    return templates.TemplateResponse(
        request=request, name="personal.html", context={"me_user": user}
    )


@router.post("/admin/personal")
async def save_personal(
    request: Request,
    telegram_id: int = Form(...),
    custom_prompt: str = Form(""),
    hh_search_queries: str = Form(""),
) -> RedirectResponse:
    """Save personal preferences for the current me user."""
    queries = [line.strip() for line in hh_search_queries.splitlines() if line.strip()]
    await update_current_me_preferences(telegram_id, custom_prompt.strip(), queries)
    return RedirectResponse(
        f"{request.scope.get('root_path', '')}/admin/personal", status_code=303
    )
