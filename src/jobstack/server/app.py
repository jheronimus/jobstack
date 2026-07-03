"""FastAPI server administration panel web application."""

from __future__ import annotations

import asyncio
import logging
import os
from collections.abc import AsyncGenerator
from contextlib import asynccontextmanager
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

import aiosqlite
from fastapi import BackgroundTasks, FastAPI, Form, HTTPException, Request
from fastapi.responses import HTMLResponse, RedirectResponse
from fastapi.staticfiles import StaticFiles
from fastapi.templating import Jinja2Templates

from jobstack.server.bot import start_bot_task
from jobstack.server.dashboard import (
    get_latest_run,
    get_latest_run_for_user,
    get_settings,
    job_row,
)
from jobstack.server.headhunter import router as headhunter_router
from jobstack.server.personal import (
    get_hh_cookies,
    get_me_user,
    get_optional_me_user,
)
from jobstack.server.personal import router as personal_router
from jobstack.server.runners import (
    COLLECTION_SCHEDULE_CHANGED,
    HH_COLLECTION_SCHEDULE_CHANGED,
    HH_RAISE_SCHEDULE_CHANGED,
    HH_REFRESH_SCHEDULE_CHANGED,
    PIPELINE_SCHEDULE_CHANGED,
    RUNNERS,
    run_collection_in_background,
    run_hh_collection_in_background,
    run_hh_raise_in_background,
    run_hh_refresh_in_background,
    run_pipeline_in_background,
)
from jobstack.server.schedule import router as schedule_router
from jobstack.server.scheduler import run_scheduler
from jobstack.server.status import (
    check_ai_accessible,
    check_hh_authenticated,
    check_telegram_authenticated,
)
from jobstack.server.users import router as users_router
from jobstack.settings import DB_PATH, TELEGRAM_BOT_TOKEN
from jobstack.storage.db import get_connection, run_migrations

logger = logging.getLogger(__name__)
_js_logger = logging.getLogger("jobstack")
_js_logger.setLevel(logging.INFO)
_handler = logging.StreamHandler()
_handler.setFormatter(
    logging.Formatter("%(asctime)s - %(name)s - %(levelname)s - %(message)s")
)
_js_logger.addHandler(_handler)

SERVER_DIR = Path(__file__).parent
TEMPLATES_DIR = SERVER_DIR / "templates"
STATIC_DIR = SERVER_DIR / "static"

TEMPLATES_DIR.mkdir(parents=True, exist_ok=True)
STATIC_DIR.mkdir(parents=True, exist_ok=True)


@asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncGenerator[None, None]:
    """Run database migrations and concurrently run the Telegram Bot polling."""
    conn = get_connection(DB_PATH)
    try:
        run_migrations(conn)
    finally:
        conn.close()

    bot_task = await start_bot_task(app)
    scheduler_tasks = [
        asyncio.create_task(
            run_scheduler(
                DB_PATH,
                "collection",
                "collection_runs",
                run_collection_in_background,
                COLLECTION_SCHEDULE_CHANGED,
                personal=False,
            )
        ),
        asyncio.create_task(
            run_scheduler(
                DB_PATH,
                "pipeline",
                "pipeline_runs",
                run_pipeline_in_background,
                PIPELINE_SCHEDULE_CHANGED,
                personal=True,
            )
        ),
        asyncio.create_task(
            run_scheduler(
                DB_PATH,
                "hh_collection",
                "hh_collection_runs",
                run_hh_collection_in_background,
                HH_COLLECTION_SCHEDULE_CHANGED,
                personal=False,
            )
        ),
        asyncio.create_task(
            run_scheduler(
                DB_PATH,
                "hh_raise",
                "hh_raise_runs",
                run_hh_raise_in_background,
                HH_RAISE_SCHEDULE_CHANGED,
                personal=True,
            )
        ),
        asyncio.create_task(
            run_scheduler(
                DB_PATH,
                "hh_refresh",
                "hh_refresh_runs",
                run_hh_refresh_in_background,
                HH_REFRESH_SCHEDULE_CHANGED,
                personal=True,
            )
        ),
    ]

    try:
        yield
    finally:
        for task in scheduler_tasks:
            task.cancel()
        for task in scheduler_tasks:
            try:
                await task
            except asyncio.CancelledError:
                pass
        if bot_task:
            bot_task.cancel()
            try:
                await bot_task
            except asyncio.CancelledError:
                pass
            logger.info("Telegram Bot stopped.")
        if TELEGRAM_BOT_TOKEN and hasattr(app.state, "bot"):
            await app.state.bot.session.close()


root_path = os.getenv("JOBSTACK_ROOT_PATH", "")
app = FastAPI(title="Jobstack Admin WebUI", lifespan=lifespan, root_path=root_path)
app.mount("/static", StaticFiles(directory=str(STATIC_DIR)), name="static")
templates = Jinja2Templates(directory=str(TEMPLATES_DIR))
app.include_router(users_router)
app.include_router(personal_router)
app.include_router(headhunter_router)
app.include_router(schedule_router)


# ---------------------------------------------------------------------------
# Dashboard
# ---------------------------------------------------------------------------


@app.get("/", response_class=HTMLResponse)
async def index_page(request: Request, tab: str = "dashboard") -> HTMLResponse:
    """Render index dashboard with shared and personal scheduler tables."""
    settings = await get_settings()
    me_user = await get_optional_me_user()

    active_tab = "settings" if tab == "settings" else "dashboard"

    c_run_at = settings.get("collection_run_at", "09:00")
    c_repeat = settings.get("collection_repeat_hours")
    col_run = await get_latest_run("collection_runs")

    c_hh_run_at = settings.get("hh_collection_run_at", "08:00")
    c_hh_repeat = settings.get("hh_collection_repeat_hours")
    hh_col_run = await get_latest_run("hh_collection_runs")

    shared_jobs = [
        job_row(
            "collection",
            "Telegram Collection",
            "Fetch raw job posts from configured Telegram channels",
            c_run_at,
            c_repeat,
            col_run,
            "posts_collected",
            "Collected {} posts",
        ),
        job_row(
            "hh_collection",
            "Headhunter Collection",
            "Fetch raw jobs from global Headhunter search queries",
            c_hh_run_at,
            c_hh_repeat,
            hh_col_run,
            "jobs_collected",
            "Collected {} jobs",
        ),
    ]

    me_jobs: list[dict[str, Any]] = []
    if me_user:
        user_id = me_user.telegram_id
        p_run_at = settings.get("pipeline_run_at", "10:00")
        p_repeat = settings.get("pipeline_repeat_hours")
        pip_run = await get_latest_run_for_user("pipeline_runs", user_id)

        r_hh_run_at = settings.get("hh_raise_run_at", "07:00")
        r_hh_repeat = settings.get("hh_raise_repeat_hours")
        hh_raise_run = await get_latest_run_for_user("hh_raise_runs", user_id)

        ref_hh_run_at = settings.get("hh_refresh_run_at", "12:00")
        ref_hh_repeat = settings.get("hh_refresh_repeat_hours")
        hh_ref_run = await get_latest_run_for_user("hh_refresh_runs", user_id)

        me_jobs = [
            job_row(
                "pipeline",
                "Digest Pipeline",
                "Classify new posts and deliver daily digest",
                p_run_at,
                p_repeat,
                pip_run,
                "ads_processed",
                "Processed {} ads",
            ),
            job_row(
                "hh_raise",
                "Headhunter Resume Raise",
                "Click 'Поднять в поиске' to bump resume visibility",
                r_hh_run_at,
                r_hh_repeat,
                hh_raise_run,
                "resumes_raised",
                "Raised {} times",
            ),
            job_row(
                "hh_refresh",
                "Headhunter Activity Refresh",
                "Simulate activity visits to keep score at 100%",
                ref_hh_run_at,
                ref_hh_repeat,
                hh_ref_run,
                "pages_visited",
                "Visited {} pages",
            ),
        ]

    return templates.TemplateResponse(
        request=request,
        name="index.html",
        context={
            "settings": settings,
            "shared_jobs": shared_jobs,
            "me_jobs": me_jobs,
            "me_user": me_user,
            "active_tab": active_tab,
        },
    )


# ---------------------------------------------------------------------------
# Settings
# ---------------------------------------------------------------------------


@app.post("/settings")
async def save_settings(
    request: Request,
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
    return RedirectResponse(
        url=f"{request.scope.get('root_path', '')}/?tab=settings", status_code=303
    )


# ---------------------------------------------------------------------------
# Status API
# ---------------------------------------------------------------------------


@app.get("/api/status")
async def api_status() -> dict[str, Any]:
    """Check and return status for shared external service integrations."""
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


@app.get("/api/personal-status")
async def api_personal_status() -> dict[str, Any]:
    """Check and return Headhunter status for the selected me user."""
    try:
        user = await get_me_user()
    except ValueError as exc:
        raise HTTPException(status_code=409, detail=str(exc)) from exc
    try:
        cookies = await get_hh_cookies(user.telegram_id)
    except ValueError as exc:
        return {"hh": {"ok": False, "message": str(exc)}}
    hh_ok, hh_msg = await check_hh_authenticated(cookies)
    return {"hh": {"ok": hh_ok, "message": hh_msg}}


# ---------------------------------------------------------------------------
# Run trigger / status
# ---------------------------------------------------------------------------


@app.post("/admin/run/{kind}")
async def trigger_run(kind: str, background_tasks: BackgroundTasks) -> dict[str, Any]:
    """Start manual job run in the background."""
    runner = RUNNERS.get(kind)
    if not runner:
        raise HTTPException(status_code=400, detail="Invalid job kind")

    user_id = None
    if kind != "collection":
        try:
            user = await get_me_user()
            user_id = user.telegram_id
        except ValueError as exc:
            raise HTTPException(status_code=409, detail=str(exc)) from exc

    now = datetime.now(timezone.utc).isoformat()
    table = f"{kind}_runs"

    async with aiosqlite.connect(DB_PATH) as db:
        if kind == "collection":
            cursor = await db.execute(
                f"INSERT INTO {table} (started_at, status) VALUES (?, 'running');",
                (now,),
            )
        else:
            cursor = await db.execute(
                f"INSERT INTO {table} (user_id, started_at, status) "
                "VALUES (?, ?, 'running');",
                (user_id, now),
            )
        await db.commit()
        run_id = cursor.lastrowid
        if run_id is None:
            raise HTTPException(status_code=500, detail="Failed to insert run log")

    background_tasks.add_task(runner, run_id)

    return {
        "status": "running",
        "run_id": run_id,
        "message": "Job started...",
    }


@app.get("/admin/run-status/{run_id}")
async def run_status(run_id: int) -> dict[str, Any]:
    """Get status of a specific run by looking up all run tables."""
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row

        for table, key, fmt in (
            ("collection_runs", "posts_collected", "Collected {} posts"),
            ("pipeline_runs", "ads_processed", "Processed {} ads"),
            ("hh_collection_runs", "jobs_collected", "Collected {} jobs"),
            ("hh_raise_runs", "resumes_raised", "Raised {} times"),
            ("hh_refresh_runs", "pages_visited", "Visited {} pages"),
        ):
            try:
                async with db.execute(
                    f"SELECT * FROM {table} WHERE id = ?;", (run_id,)
                ) as cursor:
                    row = await cursor.fetchone()
                    if row:
                        r = dict(row)
                        msg = (
                            fmt.format(r.get(key, 0))
                            if r["status"] == "success"
                            else r.get("error_message") or ""
                        )
                        return {
                            "status": r["status"],
                            "run_id": r["id"],
                            "message": msg,
                        }
            except Exception:  # noqa: BLE001
                pass

    raise HTTPException(status_code=404, detail="Run ID not found")
