"""Background pipeline runners for all job kinds.

Each runner is a coroutine that accepts a run_id and db_path, executes the
pipeline, and writes success/failure back to the corresponding run table.
"""

from __future__ import annotations

import asyncio
import logging
import random
from datetime import datetime, timezone
from pathlib import Path

import aiosqlite

from jobstack.agent.batch import ContextBudget
from jobstack.settings import (
    LLM_CONTEXT_SAFETY_RATIO,
    LLM_CONTEXT_TOKENS,
    LLM_MAX_OUTPUT_TOKENS,
    TELEGRAM_API_HASH,
    TELEGRAM_API_ID,
    TELEGRAM_SESSION_PATH,
)
from jobstack.storage.ads import save_digest
from jobstack.storage.db import get_connection
from jobstack.telegram.client import get_shared_client

logger = logging.getLogger(__name__)

# Process-local lock shared by manual and scheduled Telegram collection.
COLLECTION_LOCK = asyncio.Lock()

PERSONAL_RUN_TABLES = frozenset(
    {"pipeline_runs", "hh_collection_runs", "hh_raise_runs", "hh_refresh_runs"}
)


def _context_budget() -> ContextBudget:
    return ContextBudget(
        LLM_CONTEXT_TOKENS,
        LLM_CONTEXT_SAFETY_RATIO,
        LLM_MAX_OUTPUT_TOKENS,
    )


async def _mark_run_success(
    run_id: int,
    table: str,
    count_column: str,
    count: int,
    db_path: Path,
) -> None:
    """Write a completed-at timestamp, 'success' status, and count."""
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        await db.execute(
            f"UPDATE {table} SET completed_at = ?, status = 'success', "
            f"{count_column} = ? WHERE id = ?;",
            (datetime.now(timezone.utc).isoformat(), count, run_id),
        )
        await db.commit()


async def _mark_run_failed(run_id: int, table: str, error: str, db_path: Path) -> None:
    """Write a completed-at timestamp, 'failed' status, and error message."""
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        await db.execute(
            f"UPDATE {table} SET completed_at = ?, status = 'failed', "
            "error_message = ? WHERE id = ?;",
            (datetime.now(timezone.utc).isoformat(), error, run_id),
        )
        await db.commit()


async def _get_run_user(table: str, run_id: int, db_path: Path) -> int:
    """Return the captured user_id for a personal run row."""
    if table not in PERSONAL_RUN_TABLES:
        raise ValueError("Invalid personal run table.")
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        row = await (
            await db.execute(f"SELECT user_id FROM {table} WHERE id = ?;", (run_id,))
        ).fetchone()
    if row is None or row[0] is None:
        raise ValueError(f"Personal run {run_id} has no user.")
    return int(row[0])


# ---------------------------------------------------------------------------
# Telegram collection
# ---------------------------------------------------------------------------


async def run_collection_in_background(
    run_id: int,
    db_path: Path,
) -> None:
    """Public entry point: skip if another collection is running, else run."""
    if COLLECTION_LOCK.locked():
        async with aiosqlite.connect(db_path, timeout=5.0) as db:
            await db.execute(
                "UPDATE collection_runs SET "
                "completed_at = ?, status = 'skipped', "
                "error_message = 'Collection already running' WHERE id = ?;",
                (datetime.now(timezone.utc).isoformat(), run_id),
            )
            await db.commit()
        return
    async with COLLECTION_LOCK:
        await _run_collection(run_id, db_path)


async def _run_collection(run_id: int, db_path: Path) -> None:
    """Collect, AI-filter, normalize, and persist Telegram vacancies."""
    from jobstack.server.dashboard import get_ai_credentials, get_settings

    try:
        from jobstack.storage.ads import prune_retained_data
        from jobstack.telegram.fetch import fetch_jobs
        from jobstack.telegram.filter import filter_raw_telegram_posts
        from jobstack.telegram.store import (
            load_channel_checkpoints,
            save_channel_checkpoints,
            save_normalized_ads,
            save_raw_posts,
        )

        settings = await get_settings(db_path)
        settings.update(await get_ai_credentials(db_path))
        conn = get_connection(db_path)
        try:
            from datetime import timedelta

            checkpoints = load_channel_checkpoints(conn)
            started_at = datetime.now(timezone.utc)
            result = await fetch_jobs(
                session_path=TELEGRAM_SESSION_PATH,
                api_id=TELEGRAM_API_ID,
                api_hash=TELEGRAM_API_HASH,
                checkpoints=checkpoints,
                bootstrap_since=started_at - timedelta(hours=24),
                client=get_shared_client(),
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
        await _mark_run_success(
            run_id,
            "collection_runs",
            "posts_collected",
            len(result.posts),
            db_path,
        )
    except Exception as exc:  # noqa: BLE001
        await _mark_run_failed(run_id, "collection_runs", str(exc), db_path)


# ---------------------------------------------------------------------------
# Digest pipeline
# ---------------------------------------------------------------------------


async def run_pipeline_in_background(
    run_id: int,
    db_path: Path,
) -> None:
    """Run digest classification pipeline and deliver via bot."""
    from jobstack.server.bot import get_bot
    from jobstack.server.dashboard import get_ai_credentials, get_settings
    from jobstack.server.personal import get_personal_user_by_id

    try:
        user_id = await _get_run_user("pipeline_runs", run_id, db_path)
        user = await get_personal_user_by_id(user_id, db_path)
        settings = await get_settings(db_path)
        settings.update(await get_ai_credentials(db_path))
        if not settings:
            raise ValueError("Global settings not found.")

        bot = get_bot()

        from jobstack.digest.pipeline import PipelineUser, run_digest_pipeline

        conn = get_connection(db_path)
        try:
            result = await run_digest_pipeline(
                PipelineUser(
                    telegram_id=user.telegram_id,
                    custom_prompt=user.custom_prompt,
                ),
                run_id,
                settings,
                bot,
                conn,
                _context_budget(),
            )
        finally:
            conn.close()

        async with aiosqlite.connect(db_path, timeout=5.0) as db:
            await save_digest(db, result.user_id, result.digest_text)
        await _mark_run_success(
            run_id,
            "pipeline_runs",
            "ads_processed",
            result.ads_processed,
            db_path,
        )
    except Exception as exc:  # noqa: BLE001
        logger.error("Pipeline run failed: %s", exc)
        await _mark_run_failed(run_id, "pipeline_runs", str(exc), db_path)


# ---------------------------------------------------------------------------
# Headhunter runners
# ---------------------------------------------------------------------------


async def run_hh_collection_in_background(
    run_id: int,
    db_path: Path,
) -> None:
    """Run Headhunter job collection in background."""
    from jobstack.headhunter.enrich import enrich_hh_responsibilities
    from jobstack.headhunter.fetch import fetch_vacancies
    from jobstack.headhunter.store import save_normalized_ads, save_raw_jobs
    from jobstack.server.dashboard import get_ai_credentials, get_settings
    from jobstack.server.headhunter import parse_queries
    from jobstack.server.personal import get_hh_cookies

    try:
        user_id = await _get_run_user("hh_collection_runs", run_id, db_path)
        cookies = await get_hh_cookies(user_id, db_path)
        settings = await get_settings(db_path)
        settings.update(await get_ai_credentials(db_path))
        try:
            queries = parse_queries(settings.get("hh_search_queries_json", "[]"))
        except ValueError:
            queries = []
        vacancies = await fetch_vacancies(
            None,
            queries,
            cookies=cookies,
        )
        if vacancies:
            conn = get_connection(db_path)
            try:
                vacancies = await enrich_hh_responsibilities(
                    vacancies,
                    settings["openai_api_key"],
                    settings["openai_endpoint"],
                    settings["openai_model"],
                    settings["filter_prompt"],
                    run_id=run_id,
                    attempt_conn=conn,
                    budget=_context_budget(),
                )
            finally:
                conn.close()
        conn = get_connection(db_path)
        try:
            save_raw_jobs(conn, vacancies)
            save_normalized_ads(conn, vacancies)
        finally:
            conn.close()
        await _mark_run_success(
            run_id,
            "hh_collection_runs",
            "jobs_collected",
            len(vacancies),
            db_path,
        )
    except Exception as exc:  # noqa: BLE001
        await _mark_run_failed(run_id, "hh_collection_runs", str(exc), db_path)


async def run_hh_raise_in_background(
    run_id: int,
    db_path: Path,
) -> None:
    """Run Headhunter resume raise in background, one CV at a time.

    Raises each actionable CV separately, sleeping a random 5-15 minutes between
    iterations to avoid burst activity patterns on HH.
    """
    import importlib

    from jobstack.server.personal import get_hh_cookies

    raise_mod = importlib.import_module("jobstack.headhunter.raise")
    raise_resumes = raise_mod.raise_resumes

    try:
        user_id = await _get_run_user("hh_raise_runs", run_id, db_path)
        cookies = await get_hh_cookies(user_id, db_path)
        total_raised = 0
        total_discovered = 0
        total_actionable = 0
        first = True
        while True:
            if not first:
                delay = random.uniform(300, 900)  # 5-15 min
                logger.info(
                    "HH raise run_id=%s sleeping %.0fs before next CV",
                    run_id,
                    delay,
                )
                await asyncio.sleep(delay)
            first = False
            result = await raise_resumes(None, cookies=cookies, max_raises=1)
            total_discovered += result.discovered
            total_actionable += result.actionable
            total_raised += result.raised
            if result.actionable == 0:
                break
            # Guard against a wedged session: if a pass found actionable
            # buttons but could not raise any of them, re-raising the same
            # button in an infinite loop is pointless (and pins the run in
            # "running" forever). Treat zero-progress as terminal.
            if result.raised == 0:
                logger.warning(
                    "HH raise run_id=%s found %s actionable but raised 0; "
                    "aborting (likely stale HH session or unclickable button)",
                    run_id,
                    result.actionable,
                )
                raise RuntimeError(
                    "Raise made no progress: session likely stale or buttons "
                    "not actionable."
                )
        logger.info(
            "HH raise summary run_id=%s discovered=%s actionable=%s raised=%s",
            run_id,
            total_discovered,
            total_actionable,
            total_raised,
        )
        await _mark_run_success(
            run_id, "hh_raise_runs", "resumes_raised", total_raised, db_path
        )
    except Exception as exc:  # noqa: BLE001
        await _mark_run_failed(run_id, "hh_raise_runs", str(exc), db_path)


async def run_hh_refresh_in_background(
    run_id: int,
    db_path: Path,
) -> None:
    """Run Headhunter activity refresh in background."""
    from jobstack.headhunter.refresh import run_activity
    from jobstack.server.dashboard import get_settings
    from jobstack.server.headhunter import parse_queries
    from jobstack.server.personal import get_hh_cookies

    try:
        user_id = await _get_run_user("hh_refresh_runs", run_id, db_path)
        cookies = await get_hh_cookies(user_id, db_path)
        settings = await get_settings(db_path)
        try:
            queries = parse_queries(settings.get("hh_search_queries_json", "[]"))
        except ValueError:
            queries = []
        conn = get_connection(db_path)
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
        await _mark_run_success(
            run_id, "hh_refresh_runs", "pages_visited", visited, db_path
        )
    except Exception as exc:  # noqa: BLE001
        await _mark_run_failed(run_id, "hh_refresh_runs", str(exc), db_path)
