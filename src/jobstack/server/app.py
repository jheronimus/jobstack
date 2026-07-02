"""FastAPI server administration panel web application."""

from __future__ import annotations

import asyncio
import json
import logging
import os
import sqlite3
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

from jobstack.agent.attempts import AttemptEvent, record_attempt
from jobstack.agent.batch import ContextBudget
from jobstack.server.status import (
    check_ai_accessible,
    check_hh_authenticated,
    check_telegram_authenticated,
)
from jobstack.server.personal import get_optional_me_user, router as personal_router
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
    TELEGRAM_TEST_CHANNEL_LIMIT,
)
from jobstack.storage.db import get_connection, run_migrations

HH_COOKIES_PATH = Path(__file__).parents[3] / "preseed" / "hh_cookies.json"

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
    """Run database migrations and concurrently run the Telegram Bot polling."""
    conn = get_connection(DB_PATH)
    try:
        run_migrations(conn)
    finally:
        conn.close()

    bot_task = None
    if TELEGRAM_BOT_TOKEN:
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

        bot_task = asyncio.create_task(run_bot())
        logger.info("Telegram Bot started concurrently.")

    try:
        yield
    finally:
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
    me_user = await get_optional_me_user()
    col_run = await get_latest_run("collection_runs")
    pip_run = await get_latest_run("pipeline_runs")
    hh_col_run = await get_latest_run("hh_collection_runs")
    hh_raise_run = await get_latest_run("hh_raise_runs")
    hh_ref_run = await get_latest_run("hh_refresh_runs")

    c_run_at = settings.get("collection_run_at", "09:00")
    c_repeat = settings.get("collection_repeat_hours")
    c_cron = cron_from_schedule(c_run_at, c_repeat)

    p_run_at = settings.get("pipeline_run_at", "10:00")
    p_repeat = settings.get("pipeline_repeat_hours")
    p_cron = cron_from_schedule(p_run_at, p_repeat)

    c_hh_run_at = settings.get("hh_collection_run_at", "08:00")
    c_hh_repeat = settings.get("hh_collection_repeat_hours")
    c_hh_cron = cron_from_schedule(c_hh_run_at, c_hh_repeat)

    r_hh_run_at = settings.get("hh_raise_run_at", "07:00")
    r_hh_repeat = settings.get("hh_raise_repeat_hours")
    r_hh_cron = cron_from_schedule(r_hh_run_at, r_hh_repeat)

    ref_hh_run_at = settings.get("hh_refresh_run_at", "12:00")
    ref_hh_repeat = settings.get("hh_refresh_repeat_hours")
    ref_hh_cron = cron_from_schedule(ref_hh_run_at, ref_hh_repeat)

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
        {
            "kind": "hh_collection",
            "label": "Headhunter Collection",
            "description": "Fetch raw jobs from Headhunter search queries",
            "run_at": c_hh_run_at,
            "repeat_hours": c_hh_repeat or "",
            "next_run": get_next_run_label(c_hh_cron),
            "status": hh_col_run["status"] if hh_col_run else "—",
            "message": (
                f"Collected {hh_col_run.get('jobs_collected', 0)} jobs"
                if hh_col_run and hh_col_run.get("status") == "success"
                else hh_col_run.get("error_message") or ""
            )
            if hh_col_run
            else "",
            "run_id": hh_col_run["id"] if hh_col_run else "",
        },
        {
            "kind": "hh_raise",
            "label": "Headhunter Resume Raise",
            "description": "Click 'Поднять в поиске' to bump resume visibility",
            "run_at": r_hh_run_at,
            "repeat_hours": r_hh_repeat or "",
            "next_run": get_next_run_label(r_hh_cron),
            "status": hh_raise_run["status"] if hh_raise_run else "—",
            "message": (
                f"Raised {hh_raise_run.get('resumes_raised', 0)} times"
                if hh_raise_run and hh_raise_run.get("status") == "success"
                else hh_raise_run.get("error_message") or ""
            )
            if hh_raise_run
            else "",
            "run_id": hh_raise_run["id"] if hh_raise_run else "",
        },
        {
            "kind": "hh_refresh",
            "label": "Headhunter Activity Refresh",
            "description": "Simulate activity visits to keep score at 100%",
            "run_at": ref_hh_run_at,
            "repeat_hours": ref_hh_repeat or "",
            "next_run": get_next_run_label(ref_hh_cron),
            "status": hh_ref_run["status"] if hh_ref_run else "—",
            "message": (
                f"Visited {hh_ref_run.get('pages_visited', 0)} pages"
                if hh_ref_run and hh_ref_run.get("status") == "success"
                else hh_ref_run.get("error_message") or ""
            )
            if hh_ref_run
            else "",
            "run_id": hh_ref_run["id"] if hh_ref_run else "",
        },
    ]

    return templates.TemplateResponse(
        request=request,
        name="index.html",
        context={"settings": settings, "jobs": jobs, "me_user": me_user},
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
        url=f"{request.scope.get('root_path', '')}/", status_code=303
    )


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
    hh_ok, hh_msg = await check_hh_authenticated(HH_COOKIES_PATH)

    return {
        "ai": {"ok": ai_ok, "message": ai_msg},
        "telegram": {"ok": tg_ok, "message": tg_msg},
        "hh": {"ok": hh_ok, "message": hh_msg},
    }


async def run_collection_in_background(run_id: int) -> None:
    """Collect, AI-filter, normalize, and persist Telegram vacancies."""
    try:
        from jobstack.telegram.fetch import fetch_jobs
        from jobstack.telegram.filter import filter_raw_telegram_posts
        from jobstack.telegram.store import save_normalized_ads, save_raw_posts

        settings = await get_settings()
        posts = await fetch_jobs(
            session_path=TELEGRAM_SESSION_PATH,
            api_id=TELEGRAM_API_ID,
            api_hash=TELEGRAM_API_HASH,
            folder_name="HR",
            limit_per_channel=5,
            limit_channels=TELEGRAM_TEST_CHANNEL_LIMIT,
        )
        conn = get_connection(DB_PATH)
        try:
            save_raw_posts(conn, posts)
            normalized = await filter_raw_telegram_posts(
                posts,
                settings["openai_api_key"],
                settings["openai_endpoint"],
                settings["openai_model"],
                settings["filter_prompt"],
                run_id=run_id,
                attempt_conn=conn,
                budget=_context_budget(),
            )
            save_normalized_ads(conn, normalized)
            source_count = len({item.get("source_fingerprint") for item in normalized})
            logger.info(
                "Telegram collection summary run_id=%s fetched=%s "
                "normalized=%s rejected=%s",
                run_id,
                len(posts),
                len(normalized),
                max(0, len(posts) - source_count),
            )
        finally:
            conn.close()
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                """
                UPDATE collection_runs SET
                    completed_at = ?, status = 'success', posts_collected = ?
                WHERE id = ?;
                """,
                (datetime.now(timezone.utc).isoformat(), len(posts), run_id),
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
        telegram_id, custom_prompt = await _get_me_user()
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


async def run_hh_collection_in_background(run_id: int) -> None:
    """Run Headhunter job collection in background."""
    from jobstack.headhunter.fetch import fetch_vacancies
    from jobstack.headhunter.store import save_normalized_ads, save_raw_jobs

    try:
        telegram_id, _ = await _get_me_user()
        cookies = await _get_hh_cookies(telegram_id)
        vacancies = await fetch_vacancies(
            None,
            ["product manager", "project manager", "marketing"],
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
        telegram_id, _ = await _get_me_user()
        cookies = await _get_hh_cookies(telegram_id)
        raised = await raise_resumes(None, cookies=cookies)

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
        telegram_id, _ = await _get_me_user()
        cookies = await _get_hh_cookies(telegram_id)
        conn = get_connection(DB_PATH)
        try:
            visited = await run_activity(
                conn, None, max_visits=5, spread_minutes=1, cookies=cookies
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


async def _get_me_user() -> tuple[int, str]:
    """Get active 'me' user telegram_id and custom_prompt. Raise ValueError if none."""
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            """
            SELECT u.telegram_id, p.custom_prompt
            FROM users u
            LEFT JOIN user_prefs p ON u.telegram_id = p.telegram_id
            WHERE u.is_me = 1 AND u.status = 'approved';
            """
        ) as cursor:
            row = await cursor.fetchone()
    if not row:
        raise ValueError("No approved 'me' user found.")
    return row["telegram_id"], row["custom_prompt"] or ""


async def _get_hh_cookies(telegram_id: int) -> list[dict[str, Any]]:
    """Get Headhunter cookies for the specified user."""
    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT cookies_json FROM hh_sessions WHERE telegram_id = ?;",
            (telegram_id,),
        ) as cursor:
            row = await cursor.fetchone()
    if not row:
        raise ValueError("No Headhunter cookies set.")
    import json

    return json.loads(row["cookies_json"])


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

    telegram_id = None
    if kind != "collection":
        try:
            telegram_id, _ = await _get_me_user()
        except ValueError:
            telegram_id = 1

    now = datetime.now(timezone.utc).isoformat()
    table = f"{kind}_runs"

    async with aiosqlite.connect(DB_PATH) as db:
        if kind == "pipeline":
            cursor = await db.execute(
                f"INSERT INTO {table} (user_id, started_at, status) "
                "VALUES (?, ?, 'running');",
                (telegram_id, now),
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
