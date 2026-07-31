"""Job scheduler — sleep-until-next-occurrence loop for all job kinds.

One ``run_scheduler`` call handles any kind. Pass ``personal=True`` for jobs
that must fire once per user row in ``users``; ``personal=False`` for shared
jobs (collection, hh_collection) that insert a single run row with no user.

The public helpers ``cron_expression``, ``next_occurrence``,
``previous_occurrence``, and ``wait_until`` are stable test seams;
the scheduler loop delegates through them.
"""

from __future__ import annotations

import asyncio
import logging
from collections.abc import Awaitable, Callable
from datetime import datetime, timedelta, timezone
from pathlib import Path

import aiosqlite
from croniter import croniter

logger = logging.getLogger(__name__)


async def cleanup_stuck_runs(db_path: Path, run_table: str) -> int:
    """Mark any 'running' rows as 'failed' — the process that owned them is gone.

    Returns the number of rows updated.
    """
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        cur = await db.execute(
            f"UPDATE {run_table} SET status = 'failed', "
            "error_message = 'Previous process terminated unexpectedly', "
            "completed_at = ? "
            "WHERE status = 'running';",
            (utc_now().isoformat(),),
        )
        await db.commit()
        count = cur.rowcount
    if count:
        logger.info("Cleanup: marked %d stuck run(s) as failed in %s", count, run_table)
    return count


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
    """Return next future UTC occurrence, interpreting run_at in UTC+3."""
    tz_gmt3 = timezone(timedelta(hours=3))
    now_aware = now if now.tzinfo else now.replace(tzinfo=timezone.utc)
    now_gmt3 = now_aware.astimezone(tz_gmt3)
    cron_expr = cron_expression(run_at, repeat_hours)
    next_gmt3 = croniter(cron_expr, now_gmt3).get_next(datetime)
    return next_gmt3.astimezone(timezone.utc)


def previous_occurrence(
    run_at: str, repeat_hours: int | None, now: datetime
) -> datetime:
    """Return most recent past UTC occurrence, interpreting run_at in UTC+3."""
    tz_gmt3 = timezone(timedelta(hours=3))
    now_aware = now if now.tzinfo else now.replace(tzinfo=timezone.utc)
    now_gmt3 = now_aware.astimezone(tz_gmt3)
    cron_expr = cron_expression(run_at, repeat_hours)
    prev_gmt3 = croniter(cron_expr, now_gmt3).get_prev(datetime)
    return prev_gmt3.astimezone(timezone.utc)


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
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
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
    *,
    user_ids: list[int] | None = None,
) -> None:
    """Insert one run row per user and await the runner for each.

    When *user_ids* is None all approved users are used.
    """
    if user_ids is None:
        async with aiosqlite.connect(db_path, timeout=5.0) as db:
            async with db.execute(
                "SELECT telegram_id FROM users WHERE status = 'approved';"
            ) as cur:
                user_rows = await cur.fetchall()
        user_ids = [r[0] for r in user_rows]
    if not user_ids:
        logger.warning("Scheduler %s: no approved users, skipping.", kind)
        return
    for user_id in user_ids:
        async with aiosqlite.connect(db_path, timeout=5.0) as db:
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


async def _catch_up_personal(
    db_path: Path,
    kind: str,
    run_table: str,
    runner: Callable[[int, Path], Awaitable[None]],
    prev: datetime,
) -> bool:
    """Check each approved user for a missed slot; fire for any that missed."""
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        cur = await db.execute(
            "SELECT telegram_id FROM users WHERE status = 'approved';"
        )
        user_rows = await cur.fetchall()
    all_user_ids = [r[0] for r in user_rows]
    missed: list[int] = []
    for uid in all_user_ids:
        async with aiosqlite.connect(db_path, timeout=5.0) as db:
            cur = await db.execute(
                f"SELECT started_at FROM {run_table} "
                "WHERE user_id = ? AND status = 'success' "
                "ORDER BY started_at DESC LIMIT 1;",
                (uid,),
            )
            row = await cur.fetchone()
        if row is None:
            missed.append(uid)
        else:
            last = datetime.fromisoformat(row[0])
            if last < prev:
                missed.append(uid)
    if not missed:
        return False
    logger.info(
        "Catch-up %s: missed slot at %s, firing for %d user(s)",
        kind,
        prev.isoformat(),
        len(missed),
    )
    await _fire_personal(db_path, kind, run_table, runner, user_ids=missed)
    return True


async def _catch_up_shared(
    db_path: Path,
    kind: str,
    run_table: str,
    runner: Callable[[int, Path], Awaitable[None]],
    prev: datetime,
) -> bool:
    """Check for a missed shared-job slot; fire if missed."""
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        cur = await db.execute(
            f"SELECT started_at FROM {run_table} "
            "WHERE status = 'success' "
            "ORDER BY started_at DESC LIMIT 1;"
        )
        row = await cur.fetchone()
    last_run: datetime | None = None
    if row is not None:
        last_run = datetime.fromisoformat(row[0])
    if last_run is not None and last_run >= prev:
        return False
    logger.info(
        "Catch-up %s: missed slot at %s, firing now",
        kind,
        prev.isoformat(),
    )
    await _fire_shared(db_path, kind, run_table, runner)
    return True


async def catch_up_if_missed(
    db_path: Path,
    kind: str,
    run_table: str,
    runner: Callable[[int, Path], Awaitable[None]],
    *,
    personal: bool = False,
    now: Callable[[], datetime] = utc_now,
) -> bool:
    """Fire the job immediately if the most recent scheduled slot was missed.

    Returns True when a catch-up run was triggered, False otherwise.
    """
    run_at_col = f"{kind}_run_at"
    repeat_col = f"{kind}_repeat_hours"

    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        cur = await db.execute(
            f"SELECT {run_at_col}, {repeat_col} FROM global_settings WHERE id = 1;"
        )
        row = await cur.fetchone()
    if not row:
        return False
    run_at = str(row[0])
    repeat_hours = int(row[1]) if row[1] is not None else None

    prev = previous_occurrence(run_at, repeat_hours, now())

    if personal:
        return await _catch_up_personal(db_path, kind, run_table, runner, prev)
    return await _catch_up_shared(db_path, kind, run_table, runner, prev)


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

        async with aiosqlite.connect(db_path, timeout=5.0) as db:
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
