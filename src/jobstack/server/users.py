"""FastAPI router for user management and setting the designated 'me' user."""

from __future__ import annotations

import logging
from pathlib import Path

import aiosqlite
from fastapi import APIRouter, Form, Request
from fastapi.responses import HTMLResponse, RedirectResponse
from fastapi.templating import Jinja2Templates

from jobstack.server.personal import get_optional_me_user

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/admin/users")

TEMPLATES_DIR = Path(__file__).parent / "templates"
templates = Jinja2Templates(directory=str(TEMPLATES_DIR))


@router.get("", response_class=HTMLResponse)
async def list_users(request: Request) -> HTMLResponse:
    """Render the user list page."""
    db_path = request.app.state.db_path
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            """
            SELECT u.telegram_id, u.telegram_name, u.full_name, u.status, u.is_me,
                   p.custom_prompt, s.updated_at as hh_updated_at
            FROM users u
            LEFT JOIN user_prefs p ON u.telegram_id = p.telegram_id
            LEFT JOIN hh_sessions s ON u.telegram_id = s.telegram_id
            ORDER BY u.is_me DESC, u.status, u.telegram_id;
            """
        ) as cursor:
            rows = await cursor.fetchall()
            users = [dict(row) for row in rows]

    me_user = await get_optional_me_user(db_path)
    return templates.TemplateResponse(
        request=request,
        name="users.html",
        context={"users": users, "me_user": me_user, "active_tab": "users"},
    )


@router.post("/{telegram_id}/status")
async def update_status(
    request: Request, telegram_id: int, status: str = Form(...)
) -> RedirectResponse:
    """Update a user's status."""
    if status not in ("approved", "blocked", "pending"):
        status = "pending"

    db_path = request.app.state.db_path
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        await db.execute(
            "UPDATE users SET status = ? WHERE telegram_id = ?;",
            (status, telegram_id),
        )
        if status != "approved":
            # Demote from "me" if no longer approved
            await db.execute(
                "UPDATE users SET is_me = 0 WHERE telegram_id = ?;",
                (telegram_id,),
            )
        await db.commit()

    return RedirectResponse(
        url=f"{request.scope.get('root_path', '')}/admin/users", status_code=303
    )


@router.post("/{telegram_id}/set-me")
async def set_me(request: Request, telegram_id: int) -> RedirectResponse:
    """Designate a user as 'me'."""
    db_path = request.app.state.db_path
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        async with db.execute(
            "SELECT status FROM users WHERE telegram_id = ?;", (telegram_id,)
        ) as cursor:
            row = await cursor.fetchone()

        if row and row[0] == "approved":
            await db.execute("UPDATE users SET is_me = 0;")
            await db.execute(
                "UPDATE users SET is_me = 1 WHERE telegram_id = ?;",
                (telegram_id,),
            )
            await db.commit()

    return RedirectResponse(
        url=f"{request.scope.get('root_path', '')}/admin/users", status_code=303
    )


@router.post("/{telegram_id}/delete")
async def delete_user(request: Request, telegram_id: int) -> RedirectResponse:
    """Delete a user."""
    db_path = request.app.state.db_path
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        await db.execute("DELETE FROM users WHERE telegram_id = ?;", (telegram_id,))
        await db.commit()

    return RedirectResponse(
        url=f"{request.scope.get('root_path', '')}/admin/users", status_code=303
    )
