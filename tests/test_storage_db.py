"""Unit tests for the SQLite connection and migrations framework."""

from __future__ import annotations

import sqlite3
from typing import Any

import pytest

from jobstack.storage.db import (
    _migrate_hh_queries_to_global,
    get_connection,
    run_migrations,
)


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

    checkpoint_columns = {
        row[1]
        for row in conn.execute("PRAGMA table_info(telegram_channel_checkpoints);")
    }
    assert checkpoint_columns == {"channel_id", "last_message_id", "updated_at"}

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


def test_global_settings_default_queries(tmp_path: Any) -> None:
    """Test that global_settings.hh_search_queries_json defaults to []."""
    db_file = tmp_path / "defaults.db"
    conn = get_connection(db_file)
    run_migrations(conn)
    row = conn.execute(
        "SELECT hh_search_queries_json FROM global_settings WHERE id = 1;"
    ).fetchone()
    assert row is not None
    assert row[0] == "[]"
    conn.close()


def test_hh_run_tables_reject_null_user_id(tmp_path: Any) -> None:
    """Test that HH run tables reject inserts without user_id."""
    db_file = tmp_path / "null_user.db"
    conn = get_connection(db_file)
    run_migrations(conn)
    for table in ("hh_collection_runs", "hh_raise_runs", "hh_refresh_runs"):
        with pytest.raises(sqlite3.IntegrityError):
            conn.execute(
                f"INSERT INTO {table} (started_at, status) VALUES ('2026', 'running');"
            )
    conn.close()


def test_only_one_user_can_be_me(tmp_path: Any) -> None:
    """Test that a second is_me=1 insert raises IntegrityError."""
    db_file = tmp_path / "one_me.db"
    conn = get_connection(db_file)
    run_migrations(conn)
    conn.execute(
        "INSERT INTO users (telegram_id, status, is_me) VALUES (1, 'approved', 1);"
    )
    conn.commit()
    with pytest.raises(sqlite3.IntegrityError):
        conn.execute(
            "INSERT INTO users (telegram_id, status, is_me) VALUES (2, 'approved', 1);"
        )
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


def test_collection_schedule_defaults_hourly(tmp_path: Any) -> None:
    """Fresh DB seeds collection_run_at='00:05' and collection_repeat_hours=1."""
    db_file = tmp_path / "hourly_defaults.db"
    conn = get_connection(db_file)
    run_migrations(conn)
    row = conn.execute(
        "SELECT collection_run_at, collection_repeat_hours "
        "FROM global_settings WHERE id = 1;"
    ).fetchone()
    assert row is not None
    assert row[0] == "00:05"
    assert row[1] == 1
    conn.close()


def test_migrate_hh_queries_to_global(tmp_path: Any) -> None:
    """Test full logic and coverage of _migrate_hh_queries_to_global."""
    db_file = tmp_path / "migration_test.db"
    conn = sqlite3.connect(db_file)
    conn.row_factory = sqlite3.Row

    # Create tables in legacy state
    conn.execute("CREATE TABLE global_settings (id INTEGER PRIMARY KEY);")
    conn.execute("INSERT INTO global_settings (id) VALUES (1);")

    conn.execute(
        """
        CREATE TABLE user_prefs (
            telegram_id INTEGER PRIMARY KEY,
            hh_search_queries_json TEXT
        );
        """
    )
    conn.execute(
        """
        CREATE TABLE users (
            telegram_id INTEGER PRIMARY KEY,
            status TEXT,
            is_me INTEGER
        );
        """
    )

    # Insert test data (me user approved)
    conn.execute("INSERT INTO users VALUES (1, 'approved', 1);")
    conn.execute('INSERT INTO user_prefs VALUES (1, \'["query1", "query2"]\');')
    conn.commit()

    # Run migration helper
    _migrate_hh_queries_to_global(conn)

    # Verify column hh_search_queries_json was added to global_settings and updated
    cursor = conn.cursor()
    cursor.execute("SELECT hh_search_queries_json FROM global_settings WHERE id = 1;")
    row = cursor.fetchone()
    assert row is not None
    assert row[0] == '["query1", "query2"]'

    # Verify column was dropped from user_prefs
    cursor.execute("PRAGMA table_info(user_prefs);")
    cols = {r[1] for r in cursor.fetchall()}
    assert "hh_search_queries_json" not in cols

    conn.close()


def test_ai_profiles_table_created(tmp_path: Any) -> None:
    """Test that migrations create the ai_profiles table."""
    db_file = tmp_path / "test.db"
    conn = get_connection(db_file)
    run_migrations(conn)
    cursor = conn.execute("SELECT name FROM sqlite_master WHERE name = 'ai_profiles';")
    assert cursor.fetchone() is not None
    conn.close()


def test_seed_ai_profiles_adds_defaults(tmp_path: Any) -> None:
    """Test that seeding adds OpenCode Go and Deepseek V4 Flash profiles."""
    db_file = tmp_path / "test.db"
    conn = get_connection(db_file)
    run_migrations(conn)

    rows = conn.execute(
        "SELECT name, endpoint, model, api_key FROM ai_profiles ORDER BY id;"
    ).fetchall()
    names = [r["name"] for r in rows]
    assert "OpenCode Go" in names
    assert "Deepseek V4 Flash" in names

    active = conn.execute("SELECT id FROM ai_profiles WHERE is_active = 1;").fetchone()
    assert active is not None

    # The imported legacy profile had no key, so OpenCode Go becomes active.
    ocg = conn.execute(
        "SELECT is_active FROM ai_profiles WHERE name = 'OpenCode Go';"
    ).fetchone()
    assert ocg["is_active"] == 1
    conn.close()


def test_seed_ai_profiles_idempotent(tmp_path: Any) -> None:
    """Test that re-running migrations does not duplicate profiles."""
    db_file = tmp_path / "test.db"
    conn = get_connection(db_file)
    run_migrations(conn)
    run_migrations(conn)
    count = conn.execute("SELECT COUNT(*) FROM ai_profiles;").fetchone()[0]
    assert count == 3  # Imported + OpenCode Go + Deepseek V4 Flash
    conn.close()


def test_upsert_and_activate_ai_profile(tmp_path: Any) -> None:
    """Test upserting, activating, and deleting profiles."""
    from jobstack.storage.profiles import (
        delete_ai_profile,
        get_active_ai_profile,
        upsert_ai_profile,
    )

    db_file = tmp_path / "test.db"
    conn = get_connection(db_file)
    run_migrations(conn)

    pid = upsert_ai_profile(
        conn,
        profile_id=None,
        name="Custom",
        endpoint="https://custom.test/v1",
        model="custom-model",
        api_key="k1",
        is_active=True,
    )
    assert pid > 0

    active = get_active_ai_profile(conn)
    assert active is not None
    assert active["name"] == "Custom"

    # Deleting the active profile activates the first remaining one.
    delete_ai_profile(conn, pid)
    active = get_active_ai_profile(conn)
    assert active is not None
    assert active["name"] == "Imported"
    conn.close()
