"""Unit tests for the generic job scheduler."""

from __future__ import annotations

import asyncio
from datetime import datetime, timezone
from pathlib import Path
from unittest.mock import AsyncMock

import aiosqlite
import pytest

from jobstack.server.scheduler import (
    catch_up_if_missed,
    cleanup_stuck_runs,
    cron_expression,
    next_occurrence,
    previous_occurrence,
    run_scheduler,
)
from jobstack.storage.db import get_connection, run_migrations


@pytest.fixture
def anyio_backend() -> str:
    """Force anyio to use asyncio backend (aiosqlite requires it)."""
    return "asyncio"


def _dt(hour: int, minute: int) -> datetime:
    return datetime(2026, 7, 2, hour, minute, 0, tzinfo=timezone.utc)


# ---------------------------------------------------------------------------
# next_occurrence
# ---------------------------------------------------------------------------


def test_next_occurrence_after_tick() -> None:
    """12:06 UTC with hourly schedule starting 00:05 -> 13:05 UTC."""
    result = next_occurrence("00:05", 1, _dt(12, 6))
    assert result == _dt(13, 5)


def test_next_occurrence_just_before_tick() -> None:
    """00:04 UTC with 00:05 start -> 00:05 UTC same day."""
    result = next_occurrence("00:05", 1, _dt(0, 4))
    assert result == _dt(0, 5)


def test_cron_expression_daily() -> None:
    assert cron_expression("09:00", None) == "0 9 * * *"


def test_cron_expression_hourly() -> None:
    expected = "5 " + ",".join(str(h) for h in range(24)) + " * * *"
    assert cron_expression("00:05", 1) == expected


# ---------------------------------------------------------------------------
# run_scheduler (personal=False) — shared job, immediate timeout
# ---------------------------------------------------------------------------


@pytest.mark.anyio
async def test_scheduler_fires_and_creates_run_row(tmp_path: Path) -> None:
    """Scheduler inserts a running row and calls the runner on timeout."""
    db_path = tmp_path / "sched.db"
    conn = get_connection(db_path)
    run_migrations(conn)
    conn.close()

    runner = AsyncMock()
    changed = asyncio.Event()
    call_count = 0

    async def immediate_wait(ev: asyncio.Event, delay: float) -> bool:
        nonlocal call_count
        call_count += 1
        if call_count == 1:
            return False  # timeout fires the collection
        raise asyncio.CancelledError

    now_calls = 0
    fixed_now = _dt(12, 6)

    def fake_now() -> datetime:
        nonlocal now_calls
        now_calls += 1
        return fixed_now

    with pytest.raises(asyncio.CancelledError):
        await run_scheduler(
            db_path,
            "collection",
            "collection_runs",
            runner,
            changed,
            personal=False,
            now=fake_now,
            wait=immediate_wait,
        )

    runner.assert_awaited_once()
    run_id = runner.call_args.args[0]

    async with aiosqlite.connect(db_path) as db:
        row = await (
            await db.execute(
                "SELECT status FROM collection_runs WHERE id = ?;", (run_id,)
            )
        ).fetchone()
    assert row is not None
    assert row[0] == "running"


# ---------------------------------------------------------------------------
# Schedule change wins first wait; timeout wins second
# ---------------------------------------------------------------------------


@pytest.mark.anyio
async def test_scheduler_recalculates_on_event_then_fires(tmp_path: Path) -> None:
    """Event wake on first wait: recalculate. Second wait times out and fires."""
    db_path = tmp_path / "sched2.db"
    conn = get_connection(db_path)
    run_migrations(conn)
    conn.execute(
        "UPDATE global_settings "
        "SET collection_run_at = '00:05', collection_repeat_hours = 1 "
        "WHERE id = 1;"
    )
    conn.commit()
    conn.close()

    runner = AsyncMock()
    changed = asyncio.Event()
    call_count = 0

    async def staged_wait(ev: asyncio.Event, delay: float) -> bool:
        nonlocal call_count
        call_count += 1
        if call_count == 1:
            return True  # event fires — recalculate, no run
        if call_count == 2:
            return False  # timeout — run
        raise asyncio.CancelledError

    with pytest.raises(asyncio.CancelledError):
        await run_scheduler(
            db_path,
            "collection",
            "collection_runs",
            runner,
            changed,
            personal=False,
            now=lambda: _dt(12, 6),
            wait=staged_wait,
        )

    runner.assert_awaited_once()

    async with aiosqlite.connect(db_path) as db:
        count = await (
            await db.execute("SELECT COUNT(*) FROM collection_runs;")
        ).fetchone()
    assert count is not None
    assert count[0] == 1


# ---------------------------------------------------------------------------
# Cancellation propagates cleanly
# ---------------------------------------------------------------------------


@pytest.mark.anyio
async def test_scheduler_cancellation_propagates(tmp_path: Path) -> None:
    """CancelledError from wait propagates; no run row is created."""
    db_path = tmp_path / "cancel.db"
    conn = get_connection(db_path)
    run_migrations(conn)
    conn.close()

    runner = AsyncMock()
    changed = asyncio.Event()

    async def cancel_immediately(ev: asyncio.Event, delay: float) -> bool:
        raise asyncio.CancelledError

    with pytest.raises(asyncio.CancelledError):
        await run_scheduler(
            db_path,
            "collection",
            "collection_runs",
            runner,
            changed,
            personal=False,
            now=lambda: _dt(12, 6),
            wait=cancel_immediately,
        )

    runner.assert_not_awaited()

    async with aiosqlite.connect(db_path) as db:
        count = await (
            await db.execute("SELECT COUNT(*) FROM collection_runs;")
        ).fetchone()
    assert count is not None
    assert count[0] == 0


# ---------------------------------------------------------------------------
# personal=True — fires once per approved user
# ---------------------------------------------------------------------------


@pytest.mark.anyio
async def test_scheduler_personal_fires_per_user(tmp_path: Path) -> None:
    """With personal=True, one run row per approved user is inserted."""
    db_path = tmp_path / "personal.db"
    conn = get_connection(db_path)
    run_migrations(conn)
    _insert = (
        "INSERT OR IGNORE INTO users "
        "(telegram_id, telegram_name, full_name, status, is_me) "
        "VALUES (?, ?, ?, ?, 0);"
    )
    conn.execute(_insert, (111, "alice", "Alice", "approved"))
    conn.execute(_insert, (222, "bob", "Bob", "approved"))
    conn.execute(_insert, (333, "eve", "Eve", "pending"))  # not approved
    conn.commit()
    conn.close()

    call_count = 0
    runner = AsyncMock()

    async def once_then_cancel(ev: asyncio.Event, delay: float) -> bool:
        nonlocal call_count
        call_count += 1
        if call_count == 1:
            return False  # fire
        raise asyncio.CancelledError

    with pytest.raises(asyncio.CancelledError):
        await run_scheduler(
            db_path,
            "pipeline",
            "pipeline_runs",
            runner,
            asyncio.Event(),
            personal=True,
            now=lambda: _dt(8, 0),
            wait=once_then_cancel,
        )

    assert runner.await_count == 2
    async with aiosqlite.connect(db_path) as db:
        rows = await (
            await db.execute("SELECT user_id FROM pipeline_runs ORDER BY user_id;")
        ).fetchall()
    assert [r[0] for r in rows] == [111, 222]


# ---------------------------------------------------------------------------
# previous_occurrence
# ---------------------------------------------------------------------------


def test_previous_occurrence_after_tick() -> None:
    """12:06 UTC with hourly schedule starting 00:05 -> 12:05 UTC."""
    result = previous_occurrence("00:05", 1, _dt(12, 6))
    assert result == _dt(12, 5)


def test_previous_occurrence_just_after_tick() -> None:
    """12:06 UTC with daily 12:00 -> 12:00 in UTC+3 (09:00 UTC)."""
    result = previous_occurrence("12:00", None, _dt(12, 6))
    assert result == _dt(9, 0)


def test_previous_occurrence_before_first_tick_of_day() -> None:
    """06:00 UTC with daily 12:00 -> previous day 12:00 in UTC+3 (09:00 UTC)."""
    result = previous_occurrence("12:00", None, _dt(6, 0))
    assert result == datetime(2026, 7, 1, 9, 0, tzinfo=timezone.utc)


# ---------------------------------------------------------------------------
# cleanup_stuck_runs
# ---------------------------------------------------------------------------


@pytest.mark.anyio
async def test_cleanup_stuck_runs_mark_running_as_failed(tmp_path: Path) -> None:
    """Any 'running' rows become 'failed' with an explanation."""
    db_path = tmp_path / "cleanup.db"
    conn = get_connection(db_path)
    run_migrations(conn)
    conn.execute(
        "INSERT INTO collection_runs (started_at, status) VALUES (?, 'running');",
        (_dt(10, 0).isoformat(),),
    )
    conn.execute(
        "INSERT INTO collection_runs (started_at, status) VALUES (?, 'success');",
        (_dt(9, 0).isoformat(),),
    )
    conn.commit()
    conn.close()

    count = await cleanup_stuck_runs(db_path, "collection_runs")
    assert count == 1

    async with aiosqlite.connect(db_path) as db:
        rows = list(
            await (
                await db.execute(
                    "SELECT status, error_message FROM collection_runs ORDER BY id;"
                )
            ).fetchall()
        )
    assert rows[0][0] == "failed"
    assert "unexpectedly" in (rows[0][1] or "")
    assert rows[1][0] == "success"
    assert rows[1][1] is None


# ---------------------------------------------------------------------------
# catch_up_if_missed — shared jobs
# ---------------------------------------------------------------------------


@pytest.mark.anyio
async def test_catch_up_fires_when_no_runs_exist(tmp_path: Path) -> None:
    """With an empty run table, catch-up fires immediately."""
    db_path = tmp_path / "catch1.db"
    conn = get_connection(db_path)
    run_migrations(conn)
    conn.execute(
        "UPDATE global_settings SET collection_run_at = '12:00', "
        "collection_repeat_hours = NULL WHERE id = 1;"
    )
    conn.commit()
    conn.close()

    runner = AsyncMock()
    result = await catch_up_if_missed(
        db_path,
        "collection",
        "collection_runs",
        runner,
        personal=False,
        now=lambda: _dt(13, 0),
    )
    assert result is True
    runner.assert_awaited_once()


@pytest.mark.anyio
async def test_catch_up_skips_when_slot_covered(tmp_path: Path) -> None:
    """When a successful run already covers the last slot, catch-up is a no-op."""
    db_path = tmp_path / "catch2.db"
    conn = get_connection(db_path)
    run_migrations(conn)
    conn.execute(
        "UPDATE global_settings SET collection_run_at = '12:00', "
        "collection_repeat_hours = NULL WHERE id = 1;"
    )
    # Insert a success run at 12:00 — exactly the last slot before 13:00.
    conn.execute(
        "INSERT INTO collection_runs (started_at, status) VALUES (?, 'success');",
        (_dt(12, 0).isoformat(),),
    )
    conn.commit()
    conn.close()

    runner = AsyncMock()
    result = await catch_up_if_missed(
        db_path,
        "collection",
        "collection_runs",
        runner,
        personal=False,
        now=lambda: _dt(13, 0),
    )
    assert result is False
    runner.assert_not_awaited()


@pytest.mark.anyio
async def test_catch_up_fires_when_last_run_is_before_slot(tmp_path: Path) -> None:
    """When the last success is older than the prev slot, catch-up fires."""
    db_path = tmp_path / "catch3.db"
    conn = get_connection(db_path)
    run_migrations(conn)
    conn.execute(
        "UPDATE global_settings SET collection_run_at = '12:00', "
        "collection_repeat_hours = NULL WHERE id = 1;"
    )
    # Last success was yesterday at 11:00 — before today's 12:00 slot.
    conn.execute(
        "INSERT INTO collection_runs (started_at, status) VALUES (?, 'success');",
        (datetime(2026, 7, 1, 11, 0, tzinfo=timezone.utc).isoformat(),),
    )
    conn.commit()
    conn.close()

    runner = AsyncMock()
    result = await catch_up_if_missed(
        db_path,
        "collection",
        "collection_runs",
        runner,
        personal=False,
        now=lambda: _dt(13, 0),
    )
    assert result is True
    runner.assert_awaited_once()


@pytest.mark.anyio
async def test_catch_up_ignores_stuck_running_row(tmp_path: Path) -> None:
    """A stuck 'running' row does not block catch-up."""
    db_path = tmp_path / "catch4.db"
    conn = get_connection(db_path)
    run_migrations(conn)
    conn.execute(
        "UPDATE global_settings SET collection_run_at = '12:00', "
        "collection_repeat_hours = NULL WHERE id = 1;"
    )
    # A stuck running row exists at 12:00 — but no success row.
    conn.execute(
        "INSERT INTO collection_runs (started_at, status) VALUES (?, 'running');",
        (_dt(12, 0).isoformat(),),
    )
    conn.commit()
    conn.close()

    runner = AsyncMock()
    result = await catch_up_if_missed(
        db_path,
        "collection",
        "collection_runs",
        runner,
        personal=False,
        now=lambda: _dt(13, 0),
    )
    # Stuck 'running' row doesn't count; catch-up still fires.
    assert result is True
    runner.assert_awaited_once()


# ---------------------------------------------------------------------------
# catch_up_if_missed — personal jobs
# ---------------------------------------------------------------------------


@pytest.mark.anyio
async def test_catch_up_personal_fires_for_users_without_run(tmp_path: Path) -> None:
    """Only users missing a success run get a catch-up fire."""
    db_path = tmp_path / "catch5.db"
    conn = get_connection(db_path)
    run_migrations(conn)
    conn.execute(
        "UPDATE global_settings SET pipeline_run_at = '12:00', "
        "pipeline_repeat_hours = NULL WHERE id = 1;"
    )
    _insert = (
        "INSERT OR IGNORE INTO users "
        "(telegram_id, telegram_name, full_name, status, is_me) "
        "VALUES (?, ?, ?, ?, 0);"
    )
    conn.execute(_insert, (111, "alice", "Alice", "approved"))
    conn.execute(_insert, (222, "bob", "Bob", "approved"))
    # Alice has a success run at 12:00 — covers the slot before 13:00.
    conn.execute(
        "INSERT INTO pipeline_runs (user_id, started_at, status) "
        "VALUES (?, ?, 'success');",
        (111, _dt(12, 0).isoformat()),
    )
    # Bob has nothing.
    conn.commit()
    conn.close()

    runner = AsyncMock()
    result = await catch_up_if_missed(
        db_path,
        "pipeline",
        "pipeline_runs",
        runner,
        personal=True,
        now=lambda: _dt(13, 0),
    )
    assert result is True
    # Only Bob should get a run.
    assert runner.await_count == 1
    # Check that the run row was inserted for user 222.
    async with aiosqlite.connect(db_path) as db:
        rows = list(
            await (
                await db.execute(
                    "SELECT user_id FROM pipeline_runs "
                    "WHERE user_id = 222 AND status = 'running';"
                )
            ).fetchall()
        )
    assert len(rows) == 1
