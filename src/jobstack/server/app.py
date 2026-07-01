"""FastAPI server administration panel web application."""

from __future__ import annotations

import asyncio
import logging
from collections.abc import AsyncGenerator
from contextlib import asynccontextmanager
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

import aiosqlite
from croniter import croniter
from fastapi import BackgroundTasks, FastAPI, Form, HTTPException, Request
from fastapi.responses import HTMLResponse, RedirectResponse
from fastapi.staticfiles import StaticFiles
from fastapi.templating import Jinja2Templates
from pydantic import BaseModel

from jobstack.server.status import check_ai_accessible, check_telegram_authenticated
from jobstack.settings import DB_PATH
from jobstack.storage.db import get_connection, run_migrations

logger = logging.getLogger(__name__)

SERVER_DIR = Path(__file__).parent
TEMPLATES_DIR = SERVER_DIR / "templates"
STATIC_DIR = SERVER_DIR / "static"

TEMPLATES_DIR.mkdir(parents=True, exist_ok=True)
STATIC_DIR.mkdir(parents=True, exist_ok=True)


class ScheduleUpdate(BaseModel):
    run_at: str
    repeat_hours: int | None = None


@asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncGenerator[None, None]:
    """Run database schema migrations and seeding on application startup."""
    conn = get_connection(DB_PATH)
    try:
        run_migrations(conn)
    finally:
        conn.close()
    yield


app = FastAPI(title="Jobstack Admin WebUI", lifespan=lifespan)
app.mount("/static", StaticFiles(directory=str(STATIC_DIR)), name="static")
templates = Jinja2Templates(directory=str(TEMPLATES_DIR))


def cron_from_schedule(run_at: str, repeat_hours: int | None) -> str:
    """Generate cron expression from time of day and repeat hours."""
    try:
        time_str = run_at.replace(".", ":")
        hour, minute = (int(part) for part in time_str.split(":"))
        hours = [hour]
        if repeat_hours is not None and repeat_hours > 0:
            next_hour = hour + repeat_hours
            while next_hour <= 23:
                hours.append(next_hour)
                next_hour += repeat_hours
        hours_str = ",".join(str(h) for h in hours)
        return f"{minute} {hours_str} * * *"
    except Exception:  # noqa: BLE001
        return "0 9 * * *"


def get_next_run_label(cron_expr: str) -> str:
    """Calculate human-readable next run time from cron expression."""
    try:
        now = datetime.now(timezone.utc)
        iter_cron = croniter(cron_expr, now)
        next_dt = iter_cron.get_next(datetime)
        return next_dt.strftime("%Y-%m-%d %H:%M UTC")
    except Exception:  # noqa: BLE001
        return "Invalid schedule"


async def get_settings() -> dict[str, Any]:
    """Retrieve global settings from database."""
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute("SELECT * FROM global_settings WHERE id = 1;") as cursor:
            row = await cursor.fetchone()
            if row:
                return dict(row)
    return {}


async def get_latest_run(table: str) -> dict[str, Any] | None:
    """Retrieve the latest run log from specified table."""
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        try:
            async with db.execute(
                f"SELECT * FROM {table} ORDER BY id DESC LIMIT 1;"
            ) as cursor:
                row = await cursor.fetchone()
                return dict(row) if row else None
        except Exception:  # noqa: BLE001
            return None


@app.get("/", response_class=HTMLResponse)
async def index_page(request: Request) -> HTMLResponse:
    """Render index dashboard page with scheduler jobs table."""
    settings = await get_settings()
    col_run = await get_latest_run("collection_runs")
    pip_run = await get_latest_run("pipeline_runs")

    c_run_at = settings.get("collection_run_at", "09:00")
    c_repeat = settings.get("collection_repeat_hours")
    c_cron = cron_from_schedule(c_run_at, c_repeat)

    p_run_at = settings.get("pipeline_run_at", "10:00")
    p_repeat = settings.get("pipeline_repeat_hours")
    p_cron = cron_from_schedule(p_run_at, p_repeat)

    jobs = [
        {
            "kind": "collection",
            "label": "Telegram Collection",
            "description": "Fetch raw job posts from configured Telegram channels",
            "run_at": c_run_at,
            "repeat_hours": c_repeat or "",
            "next_run": get_next_run_label(c_cron),
            "status": col_run["status"] if col_run else "—",
            "message": (
                f"Collected {col_run.get('posts_collected', 0)} posts"
                if col_run and col_run.get("status") == "success"
                else col_run.get("error_message") or ""
            )
            if col_run
            else "",
            "run_id": col_run["id"] if col_run else "",
        },
        {
            "kind": "pipeline",
            "label": "Digest Pipeline",
            "description": "Classify new posts and deliver daily digest",
            "run_at": p_run_at,
            "repeat_hours": p_repeat or "",
            "next_run": get_next_run_label(p_cron),
            "status": pip_run["status"] if pip_run else "—",
            "message": (
                f"Processed {pip_run.get('ads_processed', 0)} ads"
                if pip_run and pip_run.get("status") == "success"
                else pip_run.get("error_message") or ""
            )
            if pip_run
            else "",
            "run_id": pip_run["id"] if pip_run else "",
        },
    ]

    return templates.TemplateResponse(
        request=request,
        name="index.html",
        context={"settings": settings, "jobs": jobs},
    )


@app.post("/settings")
async def save_settings(
    openai_endpoint: str = Form(...),
    openai_api_key: str = Form(""),
    openai_model: str = Form(...),
    filter_prompt: str = Form(...),
    classify_prompt: str = Form(...),
) -> RedirectResponse:
    """Update global settings in database."""
    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            """
            UPDATE global_settings SET
                openai_endpoint = ?,
                openai_api_key = ?,
                openai_model = ?,
                filter_prompt = ?,
                classify_prompt = ?
            WHERE id = 1;
            """,
            (
                openai_endpoint,
                openai_api_key,
                openai_model,
                filter_prompt,
                classify_prompt,
            ),
        )
        await db.commit()
    return RedirectResponse(url="/", status_code=303)


@app.get("/api/status")
async def api_status() -> dict[str, Any]:
    """Check and return status for external service integrations."""
    settings = await get_settings()
    api_key = settings.get("openai_api_key", "")
    base_url = settings.get("openai_endpoint", "https://api.openai.com/v1")
    model = settings.get("openai_model", "gpt-4o-mini")

    ai_ok, ai_msg = await check_ai_accessible(
        api_key=api_key,
        base_url=base_url,
        model=model,
    )
    tg_ok, tg_msg = await check_telegram_authenticated()

    return {
        "ai": {"ok": ai_ok, "message": ai_msg},
        "telegram": {"ok": tg_ok, "message": tg_msg},
    }


async def run_collection_in_background(run_id: int) -> None:
    """Simulate collection job in background."""
    try:
        await asyncio.sleep(3.0)
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                """
                UPDATE collection_runs SET
                    completed_at = ?, status = 'success', posts_collected = 12
                WHERE id = ?;
                """,
                (datetime.now(timezone.utc).isoformat(), run_id),
            )
            await db.commit()
    except Exception as exc:  # noqa: BLE001
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                """
                UPDATE collection_runs SET
                    completed_at = ?, status = 'failed', error_message = ?
                WHERE id = ?;
                """,
                (datetime.now(timezone.utc).isoformat(), str(exc), run_id),
            )
            await db.commit()


async def run_pipeline_in_background(run_id: int) -> None:
    """Simulate pipeline job in background."""
    try:
        await asyncio.sleep(3.0)
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                """
                UPDATE pipeline_runs SET
                    completed_at = ?, status = 'success', ads_processed = 7
                WHERE id = ?;
                """,
                (datetime.now(timezone.utc).isoformat(), run_id),
            )
            await db.commit()
    except Exception as exc:  # noqa: BLE001
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                """
                UPDATE pipeline_runs SET
                    completed_at = ?, status = 'failed', error_message = ?
                WHERE id = ?;
                """,
                (datetime.now(timezone.utc).isoformat(), str(exc), run_id),
            )
            await db.commit()


@app.post("/admin/schedule/{kind}")
async def update_schedule(kind: str, body: ScheduleUpdate) -> dict[str, Any]:
    """Update job schedule and return next run time."""
    if kind not in ("collection", "pipeline"):
        raise HTTPException(status_code=400, detail="Invalid job kind")

    col_run_at = f"{kind}_run_at"
    col_repeat = f"{kind}_repeat_hours"

    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            f"UPDATE global_settings SET {col_run_at} = ?, {col_repeat} = ? "
            "WHERE id = 1;",
            (body.run_at, body.repeat_hours),
        )
        await db.commit()

    cron_expr = cron_from_schedule(body.run_at, body.repeat_hours)
    return {
        "status": "success",
        "next_run_label": get_next_run_label(cron_expr),
        "run_at": body.run_at,
        "repeat_hours": body.repeat_hours or "",
    }


@app.post("/admin/run/{kind}")
async def trigger_run(kind: str, background_tasks: BackgroundTasks) -> dict[str, Any]:
    """Start manual job run in the background."""
    if kind not in ("collection", "pipeline"):
        raise HTTPException(status_code=400, detail="Invalid job kind")

    now = datetime.now(timezone.utc).isoformat()
    table = f"{kind}_runs"

    async with aiosqlite.connect(DB_PATH) as db:
        # User_id is dummy 1 for single-user context in pipeline_runs
        if kind == "pipeline":
            cursor = await db.execute(
                f"INSERT INTO {table} (user_id, started_at, status) "
                "VALUES (1, ?, 'running');",
                (now,),
            )
        else:
            cursor = await db.execute(
                f"INSERT INTO {table} (started_at, status) VALUES (?, 'running');",
                (now,),
            )
        await db.commit()
        run_id = cursor.lastrowid
        if run_id is None:
            raise HTTPException(status_code=500, detail="Failed to insert run log")

    if kind == "collection":
        background_tasks.add_task(run_collection_in_background, run_id)
    else:
        background_tasks.add_task(run_pipeline_in_background, run_id)

    return {"status": "running", "run_id": run_id, "message": "Job started..."}


@app.get("/admin/run-status/{run_id}")
async def run_status(run_id: int) -> dict[str, Any]:
    """Get status of a specific run by looking up both run tables."""
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row

        # Try collection first
        async with db.execute(
            "SELECT * FROM collection_runs WHERE id = ?;", (run_id,)
        ) as cursor:
            row = await cursor.fetchone()
            if row:
                r = dict(row)
                msg = (
                    f"Collected {r.get('posts_collected', 0)} posts"
                    if r["status"] == "success"
                    else r.get("error_message") or ""
                )
                return {"status": r["status"], "run_id": r["id"], "message": msg}

        # Try pipeline next
        async with db.execute(
            "SELECT * FROM pipeline_runs WHERE id = ?;", (run_id,)
        ) as cursor:
            row = await cursor.fetchone()
            if row:
                r = dict(row)
                msg = (
                    f"Processed {r.get('ads_processed', 0)} ads"
                    if r["status"] == "success"
                    else r.get("error_message") or ""
                )
                return {"status": r["status"], "run_id": r["id"], "message": msg}

    raise HTTPException(status_code=404, detail="Run ID not found")
