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

    conn.execute(
        "INSERT INTO ads (fingerprint, source, published_at, added_at, updated_at, "
        "body, work_mode, contacts) VALUES "
        "('legacy', 'telegram', '2026', '2026', '2026', 'body', 'remote', '[]')"
    )
    conn.commit()

    # Idempotence check (second run shouldn't raise)
    run_migrations(conn)
    legacy = conn.execute(
        "SELECT source_fingerprint FROM ads WHERE fingerprint='legacy'"
    ).fetchone()
    assert legacy[0] == "legacy"

    cursor.execute(
        "SELECT name FROM sqlite_master WHERE type='table' AND name='ai_attempts';"
    )
    assert cursor.fetchone() is not None

    cursor.execute("PRAGMA table_info(ai_attempts);")
    columns = {row[1] for row in cursor.fetchall()}
    assert columns == {
        "id",
        "run_id",
        "stage",
        "batch_id",
        "attempt",
        "fingerprints_json",
        "item_count",
        "input_tokens",
        "reserved_output_tokens",
        "duration_ms",
        "reason",
        "action",
        "outcome",
        "error_type",
        "error_message",
        "response_excerpt",
        "repaired_fields_json",
        "created_at",
    }
    conn.close()


def test_record_attempt_redacts_and_truncates(tmp_path: Any) -> None:
    """Persist diagnostics without retaining credentials or unbounded responses."""
    from jobstack.agent.attempts import AttemptEvent, record_attempt

    conn = get_connection(tmp_path / "attempts.db")
    run_migrations(conn)
    event = AttemptEvent(
        run_id=7,
        stage="classify",
        batch_id="batch-1",
        attempt=2,
        fingerprints=["fp1"],
        item_count=1,
        input_tokens=100,
        reserved_output_tokens=50,
        duration_ms=250,
        reason="parse_error",
        action="repeat",
        outcome="failed",
        error_type="ValueError",
        error_message="Authorization: Bearer secret api_key=secret",
        response_excerpt="x" * 3000,
        repaired_fields=["title"],
    )

    record_attempt(conn, event)

    row = conn.execute("SELECT * FROM ai_attempts;").fetchone()
    assert row is not None
    assert "secret" not in row["error_message"]
    assert "[redacted]" in row["error_message"]
    assert len(row["response_excerpt"]) == 2000
    assert row["fingerprints_json"] == '["fp1"]'
    assert row["repaired_fields_json"] == '["title"]'
    conn.close()
