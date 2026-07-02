"""Unit tests for the Telegram collection scheduler."""

from __future__ import annotations

import asyncio
from datetime import datetime, timezone
from pathlib import Path
from unittest.mock import AsyncMock

import aiosqlite
import pytest

from jobstack.server.collection_schedule import (
    cron_expression,
    next_occurrence,
    run_collection_scheduler,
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
# run_collection_scheduler — immediate timeout (fires once)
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
        # Second call: cancel the scheduler
        raise asyncio.CancelledError

    now_calls = 0
    fixed_now = _dt(12, 6)

    def fake_now() -> datetime:
        nonlocal now_calls
        now_calls += 1
        return fixed_now

    with pytest.raises(asyncio.CancelledError):
        await run_collection_scheduler(
            db_path,
            runner,
            changed,
            now=fake_now,
            wait=immediate_wait,
        )

    # Should have called runner exactly once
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
    # Override schedule to something identifiable after the event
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
            return False  # timeout — run the collection
        raise asyncio.CancelledError

    with pytest.raises(asyncio.CancelledError):
        await run_collection_scheduler(
            db_path,
            runner,
            changed,
            now=lambda: _dt(12, 6),
            wait=staged_wait,
        )

    # Runner called exactly once (on second wait)
    runner.assert_awaited_once()

    # Verify no spurious row was created for the first (event) iteration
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
        await run_collection_scheduler(
            db_path,
            runner,
            changed,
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
