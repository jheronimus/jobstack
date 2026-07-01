"""Unit tests for the SQLite connection and migrations framework."""

from __future__ import annotations

import sqlite3
from typing import Any

from jobstack.storage.db import get_connection, run_migrations


def test_get_connection(tmp_path: Any) -> None:
    """Test that connection factory works and sets Row factory."""
    db_file = tmp_path / "test.db"
    conn = get_connection(db_file)
    assert isinstance(conn, sqlite3.Connection)
    assert conn.row_factory is sqlite3.Row
    conn.close()


def test_run_migrations(tmp_path: Any) -> None:
    """Test that migrations are successfully executed and idempotent."""
    db_file = tmp_path / "test.db"
    conn = get_connection(db_file)

    # First run
    run_migrations(conn)

    # Check that tables exist
    cursor = conn.cursor()
    cursor.execute("SELECT name FROM sqlite_master WHERE type='table' AND name='ads';")
    assert cursor.fetchone() is not None

    cursor.execute(
        "SELECT name FROM sqlite_master "
        "WHERE type='table' AND name='raw_telegram_posts';"
    )
    assert cursor.fetchone() is not None

    # Idempotence check (second run shouldn't raise)
    run_migrations(conn)
    conn.close()
