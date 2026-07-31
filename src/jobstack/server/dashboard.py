"""Dashboard data-assembly helpers: settings read, run-log queries, job-row builder."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any

import aiosqlite
from croniter import croniter

from jobstack.server.scheduler import cron_expression


async def get_settings(db_path: Path) -> dict[str, Any]:
    """Retrieve global settings from database."""
    async with aiosqlite.connect(db_path) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute("SELECT * FROM global_settings WHERE id = 1;") as cursor:
            row = await cursor.fetchone()
            if row:
                return dict(row)
    return {}


async def get_ai_credentials(db_path: Path) -> dict[str, str]:
    """Resolve the AI credentials used by all AI-backed jobs.

    Returns the active ``ai_profiles`` row mapped to the legacy
    ``openai_*`` settings keys so existing consumers keep working. Falls
    back to the legacy ``global_settings.openai_*`` values when no profile
    is active or the table is empty (pre-migration databases).
    """
    async with aiosqlite.connect(db_path) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT api_key, endpoint, model "
            "FROM ai_profiles WHERE is_active = 1 LIMIT 1;"
        ) as cursor:
            row = await cursor.fetchone()
            if row:
                return {
                    "openai_api_key": row["api_key"],
                    "openai_endpoint": row["endpoint"],
                    "openai_model": row["model"],
                }
    async with aiosqlite.connect(db_path) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT openai_api_key, openai_endpoint, openai_model "
            "FROM global_settings WHERE id = 1;"
        ) as cursor:
            row = await cursor.fetchone()
            if row:
                return dict(row)
    return {}


async def get_ai_profiles(db_path: Path) -> list[dict[str, Any]]:
    """Return all AI profiles (active first) for the web UI."""
    async with aiosqlite.connect(db_path) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT id, name, endpoint, api_key, model, is_active "
            "FROM ai_profiles ORDER BY is_active DESC, id ASC;"
        ) as cursor:
            rows = await cursor.fetchall()
            return [dict(row) for row in rows]


async def get_latest_run(db_path: Path, table: str) -> dict[str, Any] | None:
    """Retrieve the latest run log from specified table."""
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        db.row_factory = aiosqlite.Row
        try:
            async with db.execute(
                f"SELECT * FROM {table} ORDER BY id DESC LIMIT 1;"
            ) as cursor:
                row = await cursor.fetchone()
                return dict(row) if row else None
        except Exception:  # noqa: BLE001
            return None


async def get_latest_run_for_user(
    db_path: Path, table: str, user_id: int
) -> dict[str, Any] | None:
    """Retrieve the latest personal run log for the specified user."""
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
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


def get_next_run_label(cron_expr: str) -> str:
    """Calculate human-readable next run time from cron expression in UTC+3."""
    try:
        tz_gmt3 = timezone(timedelta(hours=3))
        now_gmt3 = datetime.now(tz_gmt3)
        iter_cron = croniter(cron_expr, now_gmt3)
        next_dt = iter_cron.get_next(datetime)
        return next_dt.strftime("%Y-%m-%d %H:%M UTC+3")
    except Exception:  # noqa: BLE001
        return "Invalid schedule"


def job_row(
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
        "next_run": get_next_run_label(cron_expression(run_at, repeat_hours)),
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
