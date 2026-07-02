"""FastAPI server administration panel web application."""

from __future__ import annotations

import asyncio
import json
import logging
import os
import sqlite3
from collections.abc import AsyncGenerator
from contextlib import asynccontextmanager
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any

import aiosqlite
from croniter import croniter
from fastapi import BackgroundTasks, FastAPI, Form, HTTPException, Request
from fastapi.responses import HTMLResponse, RedirectResponse
from fastapi.staticfiles import StaticFiles
from fastapi.templating import Jinja2Templates
from pydantic import BaseModel

from jobstack.agent.attempts import AttemptEvent, record_attempt
from jobstack.agent.batch import ContextBudget
from jobstack.server.collection_schedule import (
    cron_expression,
    run_collection_scheduler,
)
from jobstack.server.headhunter import (
    router as headhunter_router,
)
from jobstack.server.personal import (
    get_hh_cookies,
    get_me_user,
    get_optional_me_user,
    get_personal_user_by_id,
)
from jobstack.server.personal import (
    router as personal_router,
)
from jobstack.server.status import (
    check_ai_accessible,
    check_hh_authenticated,
    check_telegram_authenticated,
)
from jobstack.server.users import router as users_router
from jobstack.settings import (
    DB_PATH,
    LLM_CONTEXT_SAFETY_RATIO,
    LLM_CONTEXT_TOKENS,
    LLM_MAX_OUTPUT_TOKENS,
    TELEGRAM_API_HASH,
    TELEGRAM_API_ID,
    TELEGRAM_BOT_TOKEN,
    TELEGRAM_SESSION_PATH,
)
from jobstack.storage.db import get_connection, run_migrations

logger = logging.getLogger(__name__)

SERVER_DIR = Path(__file__).parent
TEMPLATES_DIR = SERVER_DIR / "templates"
STATIC_DIR = SERVER_DIR / "static"

TEMPLATES_DIR.mkdir(parents=True, exist_ok=True)
STATIC_DIR.mkdir(parents=True, exist_ok=True)

# Process-local lock shared by manual and scheduled Telegram collection.
COLLECTION_LOCK = asyncio.Lock()
# Signalled when the collection schedule row changes; causes the scheduler
# to recalculate the next occurrence without waiting for the old deadline.
COLLECTION_SCHEDULE_CHANGED = asyncio.Event()


class ScheduleUpdate(BaseModel):
    run_at: str
    repeat_hours: int | None = None


async def _start_bot_task(app: FastAPI) -> asyncio.Task[None] | None:
    """Create and return the Telegram Bot polling task if configured."""
    if not TELEGRAM_BOT_TOKEN:
        return None
    from aiogram import Bot, Dispatcher

    from jobstack.bot.auth import AuthMiddleware
    from jobstack.bot.setup import router as bot_router

    bot = Bot(token=TELEGRAM_BOT_TOKEN)
    dp = Dispatcher()
    dp.message.middleware(AuthMiddleware())
    dp.include_router(bot_router)
    app.state.bot = bot

    async def run_bot() -> None:
        try:
            await dp.start_polling(bot)
        except Exception as exc:  # noqa: BLE001
            logger.error("Telegram Bot polling failed: %s", exc)

    task = asyncio.create_task(run_bot())
    logger.info("Telegram Bot started concurrently.")
    return task


@asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncGenerator[None, None]:
    """Run database migrations and concurrently run the Telegram Bot polling."""
    conn = get_connection(DB_PATH)
    try:
        run_migrations(conn)
    finally:
        conn.close()

    bot_task = await _start_bot_task(app)
    collection_scheduler_task = asyncio.create_task(
        run_collection_scheduler(
            DB_PATH, run_collection_in_background, COLLECTION_SCHEDULE_CHANGED
        )
    )

    try:
        yield
    finally:
        collection_scheduler_task.cancel()
        try:
            await collection_scheduler_task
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


def cron_from_schedule(run_at: str, repeat_hours: int | None) -> str:
    """Compatibility alias for cron_expression (used by dashboard tests)."""
    return cron_expression(run_at, repeat_hours)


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


async def get_latest_run_for_user(table: str, user_id: int) -> dict[str, Any] | None:
    """Retrieve the latest personal run log for the specified user."""
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        try:
            async with db.execute(
                f"SELECT * FROM {table} WHERE user_id = ? ORDER BY id DESC LIMIT 1;",
                (user_id,),
            ) as cursor:
                row = await cursor.fetchone()
                return dict(row) if row else None
        except Exception:  # noqa: BLE001
            return None


def _job_row(
    kind: str,
    label: str,
    description: str,
    run_at: str,
    repeat_hours: int | None,
    run: dict[str, Any] | None,
    success_key: str,
    success_fmt: str,
) -> dict[str, Any]:
    """Build a scheduler job row dictionary from a run log."""
    return {
        "kind": kind,
        "label": label,
        "description": description,
        "run_at": run_at,
        "repeat_hours": repeat_hours or "",
        "next_run": get_next_run_label(cron_from_schedule(run_at, repeat_hours)),
        "status": run["status"] if run else "—",
        "message": (
            success_fmt.format(run.get(success_key, 0))
            if run and run.get("status") == "success"
            else run.get("error_message") or ""
        )
        if run
        else "",
        "run_id": run["id"] if run else "",
    }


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
        _job_row(
            "collection",
            "Telegram Collection",
            "Fetch raw job posts from configured Telegram channels",
            c_run_at,
            c_repeat,
            col_run,
            "posts_collected",
            "Collected {} posts",
        ),
        _job_row(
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
            _job_row(
                "pipeline",
                "Digest Pipeline",
                "Classify new posts and deliver daily digest",
                p_run_at,
                p_repeat,
                pip_run,
                "ads_processed",
                "Processed {} ads",
            ),
            _job_row(
                "hh_raise",
                "Headhunter Resume Raise",
                "Click 'Поднять в поиске' to bump resume visibility",
                r_hh_run_at,
                r_hh_repeat,
                hh_raise_run,
                "resumes_raised",
                "Raised {} times",
            ),
            _job_row(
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


async def _mark_collection_skipped(run_id: int) -> None:
    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            "UPDATE collection_runs SET completed_at = ?, status = 'skipped', "
            "error_message = 'Collection already running' WHERE id = ?;",
            (datetime.now(timezone.utc).isoformat(), run_id),
        )
        await db.commit()


async def run_collection_in_background(run_id: int) -> None:
    """Public entry point: skip if another collection is running, else run."""
    if COLLECTION_LOCK.locked():
        await _mark_collection_skipped(run_id)
        return
    async with COLLECTION_LOCK:
        await _run_collection(run_id)


async def _run_collection(run_id: int) -> None:
    """Collect, AI-filter, normalize, and persist Telegram vacancies."""
    try:
        from jobstack.telegram.fetch import fetch_jobs
        from jobstack.telegram.filter import filter_raw_telegram_posts
        from jobstack.telegram.store import (
            load_channel_checkpoints,
            prune_retained_data,
            save_channel_checkpoints,
            save_normalized_ads,
            save_raw_posts,
        )

        settings = await get_settings()
        conn = get_connection(DB_PATH)
        try:
            checkpoints = load_channel_checkpoints(conn)
            started_at = datetime.now(timezone.utc)
            result = await fetch_jobs(
                session_path=TELEGRAM_SESSION_PATH,
                api_id=TELEGRAM_API_ID,
                api_hash=TELEGRAM_API_HASH,
                checkpoints=checkpoints,
                bootstrap_since=started_at - timedelta(hours=24),
                folder_name="HR",
            )
            save_raw_posts(conn, result.posts)
            normalized = await filter_raw_telegram_posts(
                result.posts,
                settings["openai_api_key"],
                settings["openai_endpoint"],
                settings["openai_model"],
                settings["filter_prompt"],
                run_id=run_id,
                attempt_conn=conn,
                budget=_context_budget(),
            )
            save_normalized_ads(conn, normalized)
            completed_at = datetime.now(timezone.utc)
            save_channel_checkpoints(
                conn,
                result.checkpoints,
                completed_at.isoformat(),
            )
            source_count = len({item.get("source_fingerprint") for item in normalized})
            logger.info(
                "Telegram collection summary run_id=%s channels=%s "
                "succeeded=%s failed=%s fetched=%s normalized=%s rejected=%s",
                run_id,
                result.discovered_channels,
                len(result.checkpoints),
                len(result.failed_channels),
                len(result.posts),
                len(normalized),
                max(0, len(result.posts) - source_count),
            )
            if result.failed_channels:
                failed = ", ".join(str(item) for item in result.failed_channels)
                raise RuntimeError(f"Telegram channels failed: {failed}")
            prune_retained_data(conn, completed_at)
        finally:
            conn.close()
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                """
                UPDATE collection_runs SET
                    completed_at = ?, status = 'success', posts_collected = ?
                WHERE id = ?;
                """,
                (datetime.now(timezone.utc).isoformat(), len(result.posts), run_id),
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
    """Run digest classification pipeline and deliver via bot."""
    try:
        user_id = await _get_run_user("pipeline_runs", run_id)
        user = await get_personal_user_by_id(user_id)
        telegram_id = user.telegram_id
        custom_prompt = user.custom_prompt
        settings = await get_settings()
        if not settings:
            raise ValueError("Global settings not found.")
        from jobstack.digest.classify import filter_and_classify_ads

        conn = get_connection(DB_PATH)
        try:
            ads = _load_pending_ads(conn, run_id)
            classifications = await filter_and_classify_ads(
                ads,
                settings["openai_api_key"],
                settings["openai_endpoint"],
                settings["openai_model"],
                settings["classify_prompt"],
                custom_prompt=custom_prompt,
                run_id=run_id,
                attempt_conn=conn,
                budget=_context_budget(),
            )
            if ads and not classifications:
                raise RuntimeError("AI returned no classifications for pending ads.")
            ads = await _repair_digest_ads(ads, classifications, settings, run_id, conn)
            repair_counts = {
                str(row[0]): int(row[1])
                for row in conn.execute(
                    "SELECT action, COUNT(*) FROM ai_attempts "
                    "WHERE run_id = ? AND stage = 'repair_validation' "
                    "GROUP BY action",
                    (run_id,),
                )
            }
        finally:
            conn.close()

        from jobstack.bot.delivery import send_digest

        bot = app.state.bot
        digest_text = await send_digest(bot, telegram_id, ads, classifications)
        section_counts = {
            fit: sum(1 for item in classifications if item.get("fit") == fit)
            for fit in ("strong", "moderate", "weak", "reject")
        }
        logger.info(
            "Digest pipeline summary run_id=%s pending=%s classified=%s "
            "sections=%s repaired=%s omitted_invalid=%s chars=%s",
            run_id,
            len(ads),
            len(classifications),
            section_counts,
            repair_counts.get("repair", 0),
            repair_counts.get("omit", 0),
            len(digest_text),
        )

        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "INSERT INTO digests (telegram_id, created_at, digest_text) "
                "VALUES (?, ?, ?)",
                (telegram_id, datetime.now(timezone.utc).isoformat(), digest_text),
            )
            await db.execute(
                "UPDATE pipeline_runs SET completed_at = ?, status = 'success', "
                "ads_processed = ? WHERE id = ?;",
                (datetime.now(timezone.utc).isoformat(), len(ads), run_id),
            )
            await db.commit()
    except Exception as exc:  # noqa: BLE001
        logger.error("Pipeline run failed: %s", exc)
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "UPDATE pipeline_runs SET completed_at = ?, status = 'failed', "
                "error_message = ? WHERE id = ?;",
                (datetime.now(timezone.utc).isoformat(), str(exc), run_id),
            )
            await db.commit()


def _load_pending_ads(conn: sqlite3.Connection, run_id: int) -> list[dict[str, Any]]:
    """Load ads added after the prior successful digest and before this run."""
    rows = conn.execute(
        """
        SELECT * FROM ads
        WHERE added_at > COALESCE((
            SELECT MAX(completed_at) FROM pipeline_runs
            WHERE status = 'success' AND id < ?
        ), '')
        AND added_at <= (
            SELECT started_at FROM pipeline_runs WHERE id = ?
        )
        ORDER BY added_at, fingerprint
        """,
        (run_id, run_id),
    ).fetchall()
    return [dict(row) for row in rows]


async def _repair_digest_ads(
    ads: list[dict[str, Any]],
    classifications: list[dict[str, Any]],
    settings: dict[str, Any],
    run_id: int,
    conn: sqlite3.Connection,
) -> list[dict[str, Any]]:
    """Repair accepted malformed Telegram ads once and omit terminal failures."""
    from jobstack.digest.validate import repair_ad, validate_ad
    from jobstack.telegram.filter import filter_raw_telegram_posts

    accepted = {
        str(item["fingerprint"])
        for item in classifications
        if item.get("fit") in {"strong", "moderate", "weak"}
    }
    result: list[dict[str, Any]] = []
    for ad in ads:
        fingerprint = str(ad["fingerprint"])
        errors = validate_ad(ad)
        if fingerprint not in accepted or not errors:
            result.append(ad)
            continue
        raw = _load_raw_post(conn, ad)
        if raw is None:
            _record_repair_result(conn, run_id, fingerprint, errors, False)
            continue

        source_fp = str(ad.get("source_fingerprint") or "")

        async def normalize(
            raw_post: dict[str, object], _source_fp: str = source_fp
        ) -> list[dict[str, Any]]:
            payload = {**raw_post, "fingerprint": _source_fp}
            return await filter_raw_telegram_posts(
                [payload],
                settings["openai_api_key"],
                settings["openai_endpoint"],
                settings["openai_model"],
                settings["filter_prompt"],
                run_id=run_id,
                attempt_conn=conn,
                budget=_context_budget(),
                stage="repair",
            )

        repaired, fields = await repair_ad(ad, raw, normalize)
        _record_repair_result(
            conn,
            run_id,
            fingerprint,
            fields or errors,
            repaired is not None,
        )
        if repaired is not None:
            result.append(repaired)
    return result


def _load_raw_post(
    conn: sqlite3.Connection, ad: dict[str, Any]
) -> dict[str, object] | None:
    source_fp = ad.get("source_fingerprint")
    if ad.get("source") != "telegram" or not source_fp:
        return None
    row = conn.execute(
        "SELECT payload_json FROM raw_telegram_posts WHERE fingerprint = ? "
        "ORDER BY fetched_at DESC LIMIT 1",
        (source_fp,),
    ).fetchone()
    if row is None:
        return None
    payload = json.loads(row[0])
    return payload if isinstance(payload, dict) else None


def _record_repair_result(
    conn: sqlite3.Connection,
    run_id: int,
    fingerprint: str,
    fields: list[str],
    success: bool,
) -> None:
    record_attempt(
        conn,
        AttemptEvent(
            run_id=run_id,
            stage="repair_validation",
            batch_id=f"repair-{fingerprint}",
            attempt=1,
            fingerprints=[fingerprint],
            item_count=1,
            input_tokens=0,
            reserved_output_tokens=0,
            duration_ms=0,
            reason="malformed_fields",
            action="repair" if success else "omit",
            outcome="success" if success else "failed",
            repaired_fields=fields if success else [],
        ),
    )


def _context_budget() -> ContextBudget:
    return ContextBudget(
        LLM_CONTEXT_TOKENS,
        LLM_CONTEXT_SAFETY_RATIO,
        LLM_MAX_OUTPUT_TOKENS,
    )


PERSONAL_RUN_TABLES = frozenset(
    {"pipeline_runs", "hh_collection_runs", "hh_raise_runs", "hh_refresh_runs"}
)


async def _get_run_user(table: str, run_id: int) -> int:
    """Return the captured user_id for a personal run row."""
    if table not in PERSONAL_RUN_TABLES:
        raise ValueError("Invalid personal run table.")
    async with aiosqlite.connect(DB_PATH) as db:
        row = await (
            await db.execute(f"SELECT user_id FROM {table} WHERE id = ?;", (run_id,))
        ).fetchone()
    if row is None or row[0] is None:
        raise ValueError(f"Personal run {run_id} has no user.")
    return int(row[0])


async def run_hh_collection_in_background(run_id: int) -> None:
    """Run Headhunter job collection in background."""
    from jobstack.headhunter.fetch import fetch_vacancies
    from jobstack.headhunter.store import save_normalized_ads, save_raw_jobs

    try:
        user_id = await _get_run_user("hh_collection_runs", run_id)
        cookies = await get_hh_cookies(user_id)
        settings = await get_settings()
        try:
            from jobstack.server.headhunter import parse_queries

            queries = parse_queries(settings.get("hh_search_queries_json", "[]"))
        except ValueError:
            queries = []
        vacancies = await fetch_vacancies(
            None,
            queries,
            limit_per_query=2,
            cookies=cookies,
        )
        conn = get_connection(DB_PATH)
        try:
            save_raw_jobs(conn, vacancies)
            save_normalized_ads(conn, vacancies)
        finally:
            conn.close()
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "UPDATE hh_collection_runs SET completed_at = ?, status = 'success', "
                "jobs_collected = ? WHERE id = ?;",
                (datetime.now(timezone.utc).isoformat(), len(vacancies), run_id),
            )
            await db.commit()
    except Exception as exc:  # noqa: BLE001
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "UPDATE hh_collection_runs SET completed_at = ?, status = 'failed', "
                "error_message = ? WHERE id = ?;",
                (datetime.now(timezone.utc).isoformat(), str(exc), run_id),
            )
            await db.commit()


async def run_hh_raise_in_background(run_id: int) -> None:
    """Run Headhunter resume raise in background."""
    import importlib

    raise_mod = importlib.import_module("jobstack.headhunter.raise")
    raise_resumes = raise_mod.raise_resumes

    try:
        user_id = await _get_run_user("hh_raise_runs", run_id)
        cookies = await get_hh_cookies(user_id)
        raise_result = await raise_resumes(None, cookies=cookies)
        raised = raise_result.raised
        logger.info(
            "HH raise summary run_id=%s discovered=%s actionable=%s raised=%s",
            run_id,
            raise_result.discovered,
            raise_result.actionable,
            raised,
        )

        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "UPDATE hh_raise_runs SET completed_at = ?, status = 'success', "
                "resumes_raised = ? WHERE id = ?;",
                (datetime.now(timezone.utc).isoformat(), raised, run_id),
            )
            await db.commit()
    except Exception as exc:  # noqa: BLE001
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "UPDATE hh_raise_runs SET completed_at = ?, status = 'failed', "
                "error_message = ? WHERE id = ?;",
                (datetime.now(timezone.utc).isoformat(), str(exc), run_id),
            )
            await db.commit()


async def run_hh_refresh_in_background(run_id: int) -> None:
    """Run Headhunter activity refresh in background."""
    from jobstack.headhunter.refresh import run_activity

    try:
        user_id = await _get_run_user("hh_refresh_runs", run_id)
        cookies = await get_hh_cookies(user_id)
        settings = await get_settings()
        try:
            from jobstack.server.headhunter import parse_queries

            queries = parse_queries(settings.get("hh_search_queries_json", "[]"))
        except ValueError:
            queries = []
        conn = get_connection(DB_PATH)
        try:
            visited = await run_activity(
                conn,
                None,
                max_visits=5,
                spread_minutes=1,
                cookies=cookies,
                search_queries=queries,
            )
        finally:
            conn.close()
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "UPDATE hh_refresh_runs SET completed_at = ?, status = 'success', "
                "pages_visited = ? WHERE id = ?;",
                (datetime.now(timezone.utc).isoformat(), visited, run_id),
            )
            await db.commit()
    except Exception as exc:  # noqa: BLE001
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "UPDATE hh_refresh_runs SET completed_at = ?, status = 'failed', "
                "error_message = ? WHERE id = ?;",
                (datetime.now(timezone.utc).isoformat(), str(exc), run_id),
            )
            await db.commit()


@app.post("/admin/schedule/{kind}")
async def update_schedule(kind: str, body: ScheduleUpdate) -> dict[str, Any]:
    """Update job schedule and return next run time."""
    if kind not in (
        "collection",
        "pipeline",
        "hh_collection",
        "hh_raise",
        "hh_refresh",
    ):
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

    if kind == "collection":
        COLLECTION_SCHEDULE_CHANGED.set()

    cron_expr = cron_from_schedule(body.run_at, body.repeat_hours)
    return {
        "status": "success",
        "next_run_label": get_next_run_label(cron_expr),
        "run_at": body.run_at,
        "repeat_hours": body.repeat_hours or "",
    }


RUNNERS = {
    "collection": run_collection_in_background,
    "pipeline": run_pipeline_in_background,
    "hh_collection": run_hh_collection_in_background,
    "hh_raise": run_hh_raise_in_background,
    "hh_refresh": run_hh_refresh_in_background,
}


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
