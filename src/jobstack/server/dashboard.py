"""Dashboard data-assembly helpers: settings read, run-log queries, job-row builder."""

from __future__ import annotations

from datetime import datetime, timezone
from typing import Any

import aiosqlite
from croniter import croniter

from jobstack.server.collection_schedule import cron_expression
from jobstack.settings import DB_PATH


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


def get_next_run_label(cron_expr: str) -> str:
    """Calculate human-readable next run time from cron expression."""
    try:
        now = datetime.now(timezone.utc)
        iter_cron = croniter(cron_expr, now)
        next_dt = iter_cron.get_next(datetime)
        return next_dt.strftime("%Y-%m-%d %H:%M UTC")
    except Exception:  # noqa: BLE001
        return "Invalid schedule"


def cron_from_schedule(run_at: str, repeat_hours: int | None) -> str:
    """Compatibility alias for cron_expression (used by dashboard tests)."""
    return cron_expression(run_at, repeat_hours)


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
