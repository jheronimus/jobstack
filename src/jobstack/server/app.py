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
    get_ai_credentials,
    get_ai_profiles,
    get_latest_run,
    get_latest_run_for_user,
    get_settings,
    job_row,
)
from jobstack.server.headhunter import router as headhunter_router
from jobstack.server.jobs import JOBS, get_job_spec
from jobstack.server.personal import (
    get_hh_cookies,
    get_me_user,
    get_optional_me_user,
)
from jobstack.server.personal import router as personal_router
from jobstack.server.schedule import router as schedule_router
from jobstack.server.scheduler import (
    cleanup_stuck_runs,
    run_scheduler,
)
from jobstack.server.status import (
    check_ai_accessible,
    check_hh_authenticated,
    check_telegram_authenticated,
)
from jobstack.server.users import router as users_router
from jobstack.settings import (
    DB_PATH,
    TELEGRAM_API_HASH,
    TELEGRAM_API_ID,
    TELEGRAM_BOT_TOKEN,
    TELEGRAM_SESSION_PATH,
)
from jobstack.storage.db import get_connection, run_migrations
from jobstack.storage.profiles import (
    delete_ai_profile,
    set_active_ai_profile,
    upsert_ai_profile,
)
from jobstack.telegram.client import get_shared_client, set_shared_client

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


async def _connect_shared_telegram_client(timeout: float = 5.0) -> Any | None:
    """Connect the single shared Telethon user client, or return None.

    Opening the Telethon session file from multiple clients concurrently
    locks the session database, so exactly one client is owned for the whole
    process and reused for both status checks and channel collection.

    Bounded so a slow or unreachable Telegram network cannot stall app
    startup; on timeout the client is not made available and startup
    continues without it.
    """
    if not TELEGRAM_API_ID or not TELEGRAM_API_HASH:
        return None
    from telethon import TelegramClient

    client = TelegramClient(
        str(TELEGRAM_SESSION_PATH),
        TELEGRAM_API_ID,
        TELEGRAM_API_HASH,
    )
    try:
        await asyncio.wait_for(client.connect(), timeout=timeout)
        if not await asyncio.wait_for(client.is_user_authorized(), timeout=timeout):
            await asyncio.wait_for(client.disconnect(), timeout=timeout)
            return None
        return client
    except Exception:  # noqa: BLE001
        logger.warning("Shared Telegram client failed to connect", exc_info=True)
        try:
            await asyncio.wait_for(client.disconnect(), timeout=timeout)
        except Exception:  # noqa: BLE001
            pass
        return None


async def _shutdown_shared_telegram_client(timeout: float = 3.0) -> None:
    """Disconnect the shared Telethon client if one is installed.

    Bounded so a mid-activity MTProto connection cannot hang shutdown.
    """
    shared_client = get_shared_client()
    if shared_client is None:
        return
    try:
        await asyncio.wait_for(shared_client.disconnect(), timeout=timeout)
    except Exception:  # noqa: BLE001
        logger.warning("Shared Telegram client disconnect failed", exc_info=True)
    set_shared_client(None)


async def _cancel_tasks(
    tasks: list[asyncio.Task[Any]], *, timeout: float = 3.0
) -> None:
    """Cancel asyncio tasks and wait up to *timeout* seconds for them to unwind.

    Tasks still pending after the deadline are abandoned rather than awaited,
    so blocking work (e.g. ``asyncio.to_thread``) cannot stall shutdown.
    """
    if not tasks:
        return
    for task in tasks:
        task.cancel()
    done, pending = await asyncio.wait(tasks, timeout=timeout)
    for task in pending:
        logger.warning(
            "Task %r did not stop within %.1fs; leaving it to unwind",
            task,
            timeout,
        )
    for task in done:
        if task.cancelled():
            continue
        if task.exception() is not None:
            logger.warning("Task %r raised during shutdown", task, exc_info=True)


@asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncGenerator[None, None]:
    """Run database migrations and concurrently run the Telegram Bot polling."""
    conn = get_connection(DB_PATH)
    try:
        run_migrations(conn)
    finally:
        conn.close()

    bot_task = await start_bot_task(app, DB_PATH)
    set_shared_client(await _connect_shared_telegram_client())

    # Mark any runs left "running" from a previous crashed process as failed.
    await asyncio.gather(*(cleanup_stuck_runs(DB_PATH, job.run_table) for job in JOBS))

    scheduler_tasks = [
        asyncio.create_task(
            run_scheduler(
                DB_PATH,
                job.kind,
                job.run_table,
                job.runner,
                job.schedule_changed,
                personal=job.personal,
            )
        )
        for job in JOBS
    ]

    try:
        yield
    finally:
        await _cancel_tasks(scheduler_tasks)
        if bot_task:
            await _cancel_tasks([bot_task])
            logger.info("Telegram Bot stopped.")
        if TELEGRAM_BOT_TOKEN and hasattr(app.state, "bot"):
            await asyncio.wait_for(app.state.bot.session.close(), timeout=3.0)
        await _shutdown_shared_telegram_client()


class StripJobstackPrefix:
    """ASGI middleware serving the app under an optional /jobstack/ subpath.

    Advertises the subpath as the ASGI ``root_path`` so templates render
    ``/jobstack/``-prefixed URLs and Starlette matches routes and mounts with
    the prefix stripped. Redirect ``Location`` headers are rewritten to keep
    the prefix so the browser stays under it.

    Accepts the inner ASGI app. Returns an ASGI callable.
    """

    _PREFIX = "/jobstack"

    def __init__(self, inner: Any) -> None:
        self.inner = inner

    async def __call__(self, scope: dict[str, Any], receive: Any, send: Any) -> None:
        if scope["type"] != "http":
            await self.inner(scope, receive, send)
            return
        # Advertise the subpath as root_path: templates and JS render
        # /jobstack/-prefixed URLs, and Starlette's get_route_path() strips the
        # prefix when matching routes and mounts. Paths are left untouched so
        # mounted apps (StaticFiles) can resolve the remaining path via
        # their own root_path.
        scope["root_path"] = self._PREFIX
        await self.inner(scope, receive, self._prefixed_send(send))

    def _prefixed_send(self, send: Any) -> Any:
        prefix = self._PREFIX.encode("latin-1")

        def send_with_prefix(message: dict[str, Any]) -> Any:
            if message["type"] == "http.response.start":
                headers = message.get("headers")
                if headers:
                    rewritten = [
                        (key, prefix + value)
                        if key.lower() == b"location"
                        and value.startswith(b"/")
                        and not value.startswith(prefix)
                        else (key, value)
                        for key, value in headers
                    ]
                    message["headers"] = rewritten
            return send(message)

        return send_with_prefix


root_path = os.getenv("JOBSTACK_ROOT_PATH", "")
app = FastAPI(title="Jobstack Admin WebUI", lifespan=lifespan, root_path=root_path)
app.add_middleware(StripJobstackPrefix)
app.state.db_path = DB_PATH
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
    db_path = request.app.state.db_path
    settings = await get_settings(db_path)
    me_user = await get_optional_me_user(db_path)
    ai_profiles = await get_ai_profiles(db_path)

    active_tab = "settings" if tab == "settings" else "dashboard"

    shared_jobs: list[dict[str, Any]] = []
    me_jobs: list[dict[str, Any]] = []
    for job in JOBS:
        run_at = settings.get(f"{job.kind}_run_at", job.default_run_at)
        repeat = settings.get(f"{job.kind}_repeat_hours", job.default_repeat_hours)
        if job.personal:
            if me_user is None:
                continue
            run = await get_latest_run_for_user(
                db_path, job.run_table, me_user.telegram_id
            )
            target = me_jobs
        else:
            run = await get_latest_run(db_path, job.run_table)
            target = shared_jobs
        target.append(
            job_row(
                job.kind,
                job.label,
                job.description,
                run_at,
                repeat,
                run,
                job.success_key,
                job.success_fmt,
            )
        )

    return templates.TemplateResponse(
        request=request,
        name="index.html",
        context={
            "settings": settings,
            "ai_profiles": ai_profiles,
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
    filter_prompt: str = Form(...),
    classify_prompt: str = Form(...),
) -> RedirectResponse:
    """Update global settings in database."""
    db_path = request.app.state.db_path
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        await db.execute(
            """
            UPDATE global_settings SET
                filter_prompt = ?,
                classify_prompt = ?
            WHERE id = 1;
            """,
            (filter_prompt, classify_prompt),
        )
        await db.commit()
    return RedirectResponse(
        url=f"{request.scope.get('root_path', '')}/?tab=settings", status_code=303
    )


# ---------------------------------------------------------------------------
# AI provider profiles
# ---------------------------------------------------------------------------


def _profile_redirect(request: Request) -> RedirectResponse:
    """Redirect back to the settings tab under the active subpath."""
    return RedirectResponse(
        url=f"{request.scope.get('root_path', '')}/?tab=settings", status_code=303
    )


@app.post("/admin/ai-profiles")
async def save_ai_profile(
    request: Request,
    profile_id: int = Form(0),
    name: str = Form(...),
    endpoint: str = Form(...),
    model: str = Form(...),
    api_key: str = Form(""),
) -> RedirectResponse:
    """Insert or update an AI provider profile.

    When editing an existing profile and no new key is supplied, the stored
    key is preserved so re-saving a profile does not wipe its credentials.
    Activation is handled separately via the Activate button in the table.
    """
    db_path = request.app.state.db_path

    def _do() -> None:
        conn = get_connection(db_path)
        try:
            with conn:
                resolved_key = api_key.strip()
                if profile_id and not resolved_key:
                    existing = conn.execute(
                        "SELECT api_key FROM ai_profiles WHERE id = ?;",
                        (profile_id,),
                    ).fetchone()
                    if existing:
                        resolved_key = existing["api_key"] or ""
                upsert_ai_profile(
                    conn,
                    profile_id=profile_id or None,
                    name=name.strip(),
                    endpoint=endpoint.strip(),
                    model=model.strip(),
                    api_key=resolved_key,
                    is_active=False,
                )
        finally:
            conn.close()

    await asyncio.to_thread(_do)
    return _profile_redirect(request)


@app.post("/admin/ai-profiles/{profile_id}/activate")
async def activate_ai_profile(request: Request, profile_id: int) -> RedirectResponse:
    """Mark the given AI provider profile as the single active one."""
    db_path = request.app.state.db_path

    def _do() -> None:
        conn = get_connection(db_path)
        try:
            with conn:
                set_active_ai_profile(conn, profile_id)
        finally:
            conn.close()

    await asyncio.to_thread(_do)
    return _profile_redirect(request)


@app.post("/admin/ai-profiles/{profile_id}/delete")
async def delete_ai_profile_route(
    request: Request, profile_id: int
) -> RedirectResponse:
    """Delete an AI provider profile."""
    db_path = request.app.state.db_path

    def _do() -> None:
        conn = get_connection(db_path)
        try:
            with conn:
                delete_ai_profile(conn, profile_id)
        finally:
            conn.close()

    await asyncio.to_thread(_do)
    return _profile_redirect(request)


# ---------------------------------------------------------------------------
# Status API
# ---------------------------------------------------------------------------


@app.get("/api/status")
async def api_status() -> dict[str, Any]:
    """Check and return status for shared external service integrations."""
    ai_creds = await get_ai_credentials(DB_PATH)
    api_key = ai_creds.get("openai_api_key", "")
    base_url = ai_creds.get("openai_endpoint", "https://api.openai.com/v1")
    model = ai_creds.get("openai_model", "gpt-4o-mini")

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
        user = await get_me_user(DB_PATH)
    except ValueError as exc:
        raise HTTPException(status_code=409, detail=str(exc)) from exc
    try:
        cookies = await get_hh_cookies(user.telegram_id, DB_PATH)
    except ValueError as exc:
        return {"hh": {"ok": False, "message": str(exc)}}
    hh_ok, hh_msg = await check_hh_authenticated(cookies)
    return {"hh": {"ok": hh_ok, "message": hh_msg}}


@app.get("/api/jobs-status")
async def api_jobs_status() -> dict[str, Any]:
    """Return the same per-job status rows the dashboard renders.

    Mirrors index_page so `just status` can surface the scheduler state
    without opening the WebUI: latest run status, message, and next run
    for every configured job kind (shared and the designated me user).
    """
    settings = await get_settings(DB_PATH)
    me_user = await get_optional_me_user(DB_PATH)

    shared_jobs: list[dict[str, Any]] = []
    me_jobs: list[dict[str, Any]] = []
    for job in JOBS:
        run_at = settings.get(f"{job.kind}_run_at", job.default_run_at)
        repeat = settings.get(f"{job.kind}_repeat_hours", job.default_repeat_hours)
        if job.personal:
            if me_user is None:
                continue
            run = await get_latest_run_for_user(
                DB_PATH, job.run_table, me_user.telegram_id
            )
            target = me_jobs
        else:
            run = await get_latest_run(DB_PATH, job.run_table)
            target = shared_jobs
        target.append(
            job_row(
                job.kind,
                job.label,
                job.description,
                run_at,
                repeat,
                run,
                job.success_key,
                job.success_fmt,
            )
        )

    return {"shared": shared_jobs, "me": me_jobs}


# ---------------------------------------------------------------------------
# Run trigger / status
# ---------------------------------------------------------------------------


@app.post("/admin/run/{kind}")
async def trigger_run(kind: str, background_tasks: BackgroundTasks) -> dict[str, Any]:
    """Start manual job run in the background."""
    try:
        spec = get_job_spec(kind)
    except KeyError as exc:
        raise HTTPException(status_code=400, detail="Invalid job kind") from exc

    user_id = None
    if spec.personal:
        try:
            user = await get_me_user(DB_PATH)
            user_id = user.telegram_id
        except ValueError as exc:
            raise HTTPException(status_code=409, detail=str(exc)) from exc

    now = datetime.now(timezone.utc).isoformat()

    async with aiosqlite.connect(DB_PATH, timeout=5.0) as db:
        if spec.personal:
            cursor = await db.execute(
                f"INSERT INTO {spec.run_table} (user_id, started_at, status) "
                "VALUES (?, ?, 'running');",
                (user_id, now),
            )
        else:
            cursor = await db.execute(
                f"INSERT INTO {spec.run_table} (started_at, status) "
                "VALUES (?, 'running');",
                (now,),
            )
        await db.commit()
        run_id = cursor.lastrowid
        if run_id is None:
            raise HTTPException(status_code=500, detail="Failed to insert run log")

    background_tasks.add_task(spec.runner, run_id, DB_PATH)

    return {
        "status": "running",
        "run_id": run_id,
        "message": "Job started...",
    }


@app.get("/admin/run-status/{kind}/{run_id}")
async def run_status(kind: str, run_id: int) -> dict[str, Any]:
    """Get status of a specific run for a specific job kind.

    The run id is scoped to the job's own run table: ids are per-table
    autoincrement, so looking up a bare id across all tables can match a
    different job's run (e.g. a collection row) and report its message.
    """
    try:
        job = get_job_spec(kind)
    except KeyError as exc:
        raise HTTPException(status_code=400, detail="Invalid job kind") from exc

    async with aiosqlite.connect(DB_PATH, timeout=5.0) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            f"SELECT * FROM {job.run_table} WHERE id = ?;", (run_id,)
        ) as cursor:
            row = await cursor.fetchone()
            if row:
                r = dict(row)
                msg = (
                    job.success_fmt.format(r.get(job.success_key, 0))
                    if r["status"] == "success"
                    else r.get("error_message") or ""
                )
                return {
                    "status": r["status"],
                    "run_id": r["id"],
                    "message": msg,
                }

    raise HTTPException(status_code=404, detail="Run ID not found")
