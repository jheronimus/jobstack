"""Job scheduler — sleep-until-next-occurrence loop for all job kinds.

One ``run_scheduler`` call handles any kind. Pass ``personal=True`` for jobs
that must fire once per user row in ``users``; ``personal=False`` for shared
jobs (collection, hh_collection) that insert a single run row with no user.

The public helpers ``cron_expression``, ``next_occurrence``, and ``wait_until``
are stable test seams; the scheduler loop delegates through them.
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


async def _fire_shared(
    db_path: Path,
    kind: str,
    run_table: str,
    runner: Callable[[int, Path], Awaitable[None]],
) -> None:
    """Insert one shared run row and await the runner."""
    async with aiosqlite.connect(db_path) as db:
        cur = await db.execute(
            f"INSERT INTO {run_table} (started_at, status) VALUES (?, 'running');",
            (utc_now().isoformat(),),
        )
        await db.commit()
    run_id = cur.lastrowid
    if run_id is None:
        raise RuntimeError(f"Failed to insert {run_table} row")
    logger.info("Scheduler %s: starting run_id=%s", kind, run_id)
    await runner(run_id, db_path)


async def _fire_personal(
    db_path: Path,
    kind: str,
    run_table: str,
    runner: Callable[[int, Path], Awaitable[None]],
) -> None:
    """Insert one run row per approved user and await the runner for each."""
    async with aiosqlite.connect(db_path) as db:
        async with db.execute(
            "SELECT telegram_id FROM users WHERE status = 'approved';"
        ) as cur:
            user_rows = await cur.fetchall()
    user_ids = [r[0] for r in user_rows]
    if not user_ids:
        logger.warning("Scheduler %s: no approved users, skipping.", kind)
        return
    for user_id in user_ids:
        async with aiosqlite.connect(db_path) as db:
            cur = await db.execute(
                f"INSERT INTO {run_table} (user_id, started_at, status) "
                "VALUES (?, ?, 'running');",
                (user_id, utc_now().isoformat()),
            )
            await db.commit()
        run_id = cur.lastrowid
        if run_id is None:
            raise RuntimeError(f"Failed to insert {run_table} row")
        logger.info(
            "Scheduler %s: starting run_id=%s user_id=%s", kind, run_id, user_id
        )
        await runner(run_id, db_path)


async def run_scheduler(
    db_path: Path,
    kind: str,
    run_table: str,
    runner: Callable[[int, Path], Awaitable[None]],
    changed: asyncio.Event,
    *,
    personal: bool = False,
    now: Callable[[], datetime] = utc_now,
    wait: WaitUntil = wait_until,
) -> None:
    """Loop forever: sleep until next scheduled occurrence, then fire runner.

    Args:
        db_path: Path to the SQLite database.
        kind: Job kind string; DB columns are ``{kind}_run_at`` /
            ``{kind}_repeat_hours``.
        run_table: Name of the run-log table to insert into.
        runner: Coroutine factory called with the new ``run_id`` and ``db_path``.
        changed: Event signalled when the schedule row for this kind changes;
            causes the loop to recalculate without running.
        personal: When True, reads all approved ``telegram_id``s from ``users``
            and fires one run per user, capturing ``user_id`` in the run row.
            When False, inserts a single run row with no user.
        now: Injectable clock (tests override this).
        wait: Injectable sleep primitive (tests override this).

    Exits only via CancelledError.
    """
    run_at_col = f"{kind}_run_at"
    repeat_col = f"{kind}_repeat_hours"

    while True:
        run_at: str = "00:05"
        repeat_hours: int | None = None

        async with aiosqlite.connect(db_path) as db:
            async with db.execute(
                f"SELECT {run_at_col}, {repeat_col} FROM global_settings WHERE id = 1;"
            ) as cur:
                row = await cur.fetchone()
        if row:
            run_at = str(row[0])
            repeat_hours = int(row[1]) if row[1] is not None else None

        changed.clear()
        deadline = next_occurrence(run_at, repeat_hours, now())
        delay = (deadline - now()).total_seconds()
        logger.info(
            "Scheduler %s: next run at %s (in %.0fs)",
            kind,
            deadline.isoformat(),
            max(0.0, delay),
        )

        woken_by_event = await wait(changed, delay)
        if woken_by_event:
            logger.info("Scheduler %s: schedule changed; recalculating.", kind)
            continue

        if personal:
            await _fire_personal(db_path, kind, run_table, runner)
        else:
            await _fire_shared(db_path, kind, run_table, runner)
