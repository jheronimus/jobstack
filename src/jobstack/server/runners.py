"""Background pipeline runners for all job kinds.

Each runner is a coroutine that accepts a run_id, executes the pipeline,
and writes success/failure back to the corresponding run table.
"""

from __future__ import annotations

import asyncio
import json
import logging
import sqlite3
from datetime import datetime, timezone
from typing import Any

import aiosqlite

from jobstack.agent.attempts import AttemptEvent, record_attempt
from jobstack.agent.batch import ContextBudget
from jobstack.settings import (
    DB_PATH,
    LLM_CONTEXT_SAFETY_RATIO,
    LLM_CONTEXT_TOKENS,
    LLM_MAX_OUTPUT_TOKENS,
    TELEGRAM_API_HASH,
    TELEGRAM_API_ID,
    TELEGRAM_SESSION_PATH,
)
from jobstack.storage.db import get_connection

logger = logging.getLogger(__name__)

# Process-local lock shared by manual and scheduled Telegram collection.
COLLECTION_LOCK = asyncio.Lock()
# Signalled when the collection schedule row changes; causes the scheduler
# to recalculate the next occurrence without waiting for the old deadline.
COLLECTION_SCHEDULE_CHANGED = asyncio.Event()

PERSONAL_RUN_TABLES = frozenset(
    {"pipeline_runs", "hh_collection_runs", "hh_raise_runs", "hh_refresh_runs"}
)


def _context_budget() -> ContextBudget:
    return ContextBudget(
        LLM_CONTEXT_TOKENS,
        LLM_CONTEXT_SAFETY_RATIO,
        LLM_MAX_OUTPUT_TOKENS,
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


# ---------------------------------------------------------------------------
# Telegram collection
# ---------------------------------------------------------------------------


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
    from jobstack.server.dashboard import get_settings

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
            from datetime import timedelta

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


# ---------------------------------------------------------------------------
# Digest pipeline
# ---------------------------------------------------------------------------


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


async def run_pipeline_in_background(run_id: int) -> None:
    """Run digest classification pipeline and deliver via bot."""
    from jobstack.server.dashboard import get_settings

    try:
        from jobstack.server.personal import get_personal_user_by_id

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
        from jobstack.server.bot import get_bot

        bot = get_bot()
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


# ---------------------------------------------------------------------------
# Headhunter runners
# ---------------------------------------------------------------------------


async def run_hh_collection_in_background(run_id: int) -> None:
    """Run Headhunter job collection in background."""
    from jobstack.headhunter.fetch import fetch_vacancies
    from jobstack.headhunter.store import save_normalized_ads, save_raw_jobs
    from jobstack.server.dashboard import get_settings
    from jobstack.server.headhunter import parse_queries
    from jobstack.server.personal import get_hh_cookies

    try:
        user_id = await _get_run_user("hh_collection_runs", run_id)
        cookies = await get_hh_cookies(user_id)
        settings = await get_settings()
        try:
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

    from jobstack.server.personal import get_hh_cookies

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
    from jobstack.server.dashboard import get_settings
    from jobstack.server.headhunter import parse_queries
    from jobstack.server.personal import get_hh_cookies

    try:
        user_id = await _get_run_user("hh_refresh_runs", run_id)
        cookies = await get_hh_cookies(user_id)
        settings = await get_settings()
        try:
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


# ---------------------------------------------------------------------------
# Dispatch table
# ---------------------------------------------------------------------------

RUNNERS = {
    "collection": run_collection_in_background,
    "pipeline": run_pipeline_in_background,
    "hh_collection": run_hh_collection_in_background,
    "hh_raise": run_hh_raise_in_background,
    "hh_refresh": run_hh_refresh_in_background,
}
