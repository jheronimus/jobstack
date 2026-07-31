"""FastAPI router for global Headhunter search queries settings."""

from __future__ import annotations

import json
import logging
from pathlib import Path

import aiosqlite
from fastapi import APIRouter, Form, Request
from fastapi.responses import HTMLResponse, RedirectResponse
from fastapi.templating import Jinja2Templates

from jobstack.server.personal import get_optional_me_user

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/admin/headhunter")

TEMPLATES_DIR = Path(__file__).parent / "templates"
templates = Jinja2Templates(directory=str(TEMPLATES_DIR))


def parse_queries(raw: str | None) -> list[str]:
    """Parse and validate stored HH search query JSON."""
    queries = json.loads(raw or "[]")
    if not isinstance(queries, list) or not all(
        isinstance(query, str) and query.strip() for query in queries
    ):
        raise ValueError("Stored HH search queries must be non-empty strings.")
    return queries


@router.get("", response_class=HTMLResponse)
async def headhunter_page(request: Request) -> HTMLResponse:
    """Render the global Headhunter settings page."""
    db_path = request.app.state.db_path
    me_user = await get_optional_me_user(db_path)

    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT hh_search_queries_json FROM global_settings WHERE id = 1;"
        ) as cursor:
            row = await cursor.fetchone()

    queries = []
    if row:
        try:
            queries = parse_queries(row["hh_search_queries_json"])
        except Exception as exc:  # noqa: BLE001
            logger.warning("Failed to parse global search queries: %s", exc)

    return templates.TemplateResponse(
        request=request,
        name="headhunter.html",
        context={
            "me_user": me_user,
            "hh_search_queries": queries,
            "active_tab": "headhunter",
        },
    )


@router.post("")
async def save_headhunter(
    request: Request,
    hh_search_queries: str = Form(""),
) -> RedirectResponse:
    """Save global Headhunter search queries."""
    db_path = request.app.state.db_path
    queries = [line.strip() for line in hh_search_queries.splitlines() if line.strip()]

    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        await db.execute(
            "UPDATE global_settings SET hh_search_queries_json = ? WHERE id = 1;",
            (json.dumps(queries, ensure_ascii=False),),
        )
        await db.commit()

    return RedirectResponse(
        f"{request.scope.get('root_path', '')}/admin/headhunter", status_code=303
    )
