"""SQLite database connection and schema migrations management.

Owns the SQLite connection factory and incremental schema migration runner.
"""

from __future__ import annotations

import sqlite3
from pathlib import Path

_MIGRATIONS: list[str] = [
    "PRAGMA journal_mode = WAL;",
    """
    CREATE TABLE IF NOT EXISTS raw_telegram_posts (
        channel_id INTEGER,
        message_id INTEGER,
        folder TEXT NOT NULL,
        payload_json TEXT NOT NULL,
        fetched_at TEXT NOT NULL,
        fingerprint TEXT NOT NULL,
        PRIMARY KEY (channel_id, message_id)
    );
    """,
    """
    CREATE TABLE IF NOT EXISTS ads (
        fingerprint TEXT PRIMARY KEY,
        source TEXT NOT NULL,
        title TEXT,
        published_at TEXT NOT NULL,
        added_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        body TEXT NOT NULL,
        channel TEXT,
        employer TEXT,
        location TEXT,
        work_mode TEXT NOT NULL,
        salary TEXT,
        contacts TEXT NOT NULL,
        url TEXT
    );
    """,
    "CREATE INDEX IF NOT EXISTS idx_ads_added_at ON ads(added_at);",
]


def get_connection(db_path: Path) -> sqlite3.Connection:
    """
    Create a sqlite3 connection with WAL mode and foreign keys enabled.

    Params:
        db_path: Path to the SQLite database file.

    Returns:
        Configured sqlite3 Connection.
    """
    db_path.parent.mkdir(parents=True, exist_ok=True)
    conn = sqlite3.connect(db_path)
    conn.row_factory = sqlite3.Row
    conn.execute("PRAGMA foreign_keys = ON;")
    return conn


def run_migrations(conn: sqlite3.Connection) -> None:
    """
    Execute all predefined schema statements inside a transaction.

    Params:
        conn: Open sqlite3 connection.
    """
    with conn:
        for stmt in _MIGRATIONS:
            conn.executescript(stmt)
