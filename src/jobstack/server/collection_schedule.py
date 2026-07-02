"""Telegram collection scheduler — one loop iteration per occurrence.

Reads collection_run_at and collection_repeat_hours from the DB each cycle,
sleeps until the next UTC occurrence (or until the schedule-change event fires),
then inserts a collection_runs row and awaits the provided runner.
"""

from __future__ import annotations

import asyncio
import logging
from collections.abc import Awaitable, Callable
from datetime import datetime, timezone
from pathlib import Path

import aiosqlite
from croniter import croniter

logger = logging.getLogger(__name__)

WaitUntil = Callable[[asyncio.Event, float], Awaitable[bool]]


def cron_expression(run_at: str, repeat_hours: int | None) -> str:
    """Build a cron expression from a HH:MM string and optional repeat interval."""
    try:
        time_str = run_at.replace(".", ":")
        hour, minute = (int(p) for p in time_str.split(":"))
        hours = [hour]
        if repeat_hours is not None and repeat_hours > 0:
            next_h = hour + repeat_hours
            while next_h <= 23:
                hours.append(next_h)
                next_h += repeat_hours
        return f"{minute} {','.join(str(h) for h in hours)} * * *"
    except Exception:  # noqa: BLE001
        return "5 0 * * *"


def next_occurrence(run_at: str, repeat_hours: int | None, now: datetime) -> datetime:
    """Return the next future UTC occurrence for the given schedule."""
    return croniter(cron_expression(run_at, repeat_hours), now).get_next(datetime)


def utc_now() -> datetime:
    return datetime.now(timezone.utc)


async def wait_until(changed: asyncio.Event, delay: float) -> bool:
    """Sleep until *delay* seconds elapses or *changed* is set.

    Returns True if woken by the event, False on timeout.
    """
    try:
        await asyncio.wait_for(changed.wait(), timeout=max(0.0, delay))
    except TimeoutError:
        return False
    return True


async def _load_schedule(db_path: Path) -> tuple[str, int | None]:
    async with aiosqlite.connect(db_path) as db:
        async with db.execute(
            "SELECT collection_run_at, collection_repeat_hours "
            "FROM global_settings WHERE id = 1;"
        ) as cur:
            row = await cur.fetchone()
    if row:
        return str(row[0]), int(row[1]) if row[1] is not None else None
    return "00:05", 1


async def _insert_running_row(db_path: Path) -> int:
    async with aiosqlite.connect(db_path) as db:
        cur = await db.execute(
            "INSERT INTO collection_runs (started_at, status) VALUES (?, 'running');",
            (utc_now().isoformat(),),
        )
        await db.commit()
        run_id = cur.lastrowid
    if run_id is None:
        raise RuntimeError("Failed to insert collection_runs row")
    return run_id


async def run_collection_scheduler(
    db_path: Path,
    run_collection: Callable[[int], Awaitable[None]],
    changed: asyncio.Event,
    *,
    now: Callable[[], datetime] = utc_now,
    wait: WaitUntil = wait_until,
) -> None:
    """Loop forever: sleep until next scheduled occurrence, then run collection.

    Exits only via CancelledError.  On each loop:
    1. Load current schedule and clear the change event.
    2. Calculate deadline.
    3. Sleep until deadline or event fires.
    4. If woken by event, recalculate and sleep again.
    5. On timeout: insert a running row and await run_collection(run_id).
    """
    while True:
        run_at, repeat_hours = await _load_schedule(db_path)
        changed.clear()
        deadline = next_occurrence(run_at, repeat_hours, now())
        delay = (deadline - now()).total_seconds()
        logger.info(
            "Collection scheduler: next run at %s (in %.0fs)",
            deadline.isoformat(),
            max(0.0, delay),
        )

        woken_by_event = await wait(changed, delay)
        if woken_by_event:
            # Schedule changed — recalculate without running
            logger.info("Collection schedule changed; recalculating.")
            continue

        # Timeout: fire the collection
        run_id = await _insert_running_row(db_path)
        logger.info("Scheduled collection starting run_id=%s", run_id)
        await run_collection(run_id)
