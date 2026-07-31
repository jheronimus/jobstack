"""SQLite database connection and schema migrations management.

Owns the SQLite connection factory and incremental schema migration runner.
"""

from __future__ import annotations

import re
import sqlite3
from importlib.resources import files as resource_files
from pathlib import Path

_SQL_DIR = resource_files("jobstack.sql")


def _is_migration_filename(name: str) -> bool:
    """Return True for numbered migration files such as ``021_foo.sql``.

    Only explicit ``NNN_<snake_case>.sql`` names are loaded, so tooling
    artifacts like macOS AppleDouble files (``._000_x.sql``) are ignored.
    """
    return re.fullmatch(r"\d{3}_[a-z0-9_]+\.sql", name) is not None


def _load_sql_migrations() -> list[str]:
    """Read schema migration statements from the packaged .sql files."""
    migrations_dir = _SQL_DIR.joinpath("migrations")
    paths = sorted(
        (p for p in migrations_dir.iterdir() if _is_migration_filename(p.name)),
        key=lambda p: p.name,
    )
    if not paths:
        raise RuntimeError("no migration files found in jobstack/sql/migrations")
    return [path.read_text(encoding="utf-8") for path in paths]


_MIGRATIONS: list[str] = _load_sql_migrations()


def get_connection(db_path: Path) -> sqlite3.Connection:
    """
    Create a sqlite3 connection with WAL mode and foreign keys enabled.

    Params:
        db_path: Path to the SQLite database file.

    Returns:
        Configured sqlite3 Connection.
    """
    db_path.parent.mkdir(parents=True, exist_ok=True)
    conn = sqlite3.connect(db_path, timeout=5.0)
    conn.row_factory = sqlite3.Row
    conn.execute("PRAGMA foreign_keys = ON;")
    return conn


def seed_global_settings(conn: sqlite3.Connection) -> None:
    """Seed the default settings if they do not exist."""
    cursor = conn.cursor()
    cursor.execute("SELECT 1 FROM global_settings WHERE id = 1;")
    if cursor.fetchone() is not None:
        return

    filter_prompt = ""
    classify_prompt = ""

    prompt_dir = Path(__file__).parent.parent / "agent" / "prompts"
    filter_path = prompt_dir / "filter.txt"
    classify_path = prompt_dir / "classification.txt"

    if filter_path.exists():
        filter_prompt = filter_path.read_text(encoding="utf-8")
    if classify_path.exists():
        classify_prompt = classify_path.read_text(encoding="utf-8")

    cursor.execute(
        """
        INSERT OR IGNORE INTO global_settings (
            id, openai_endpoint, openai_api_key, openai_model,
            filter_prompt, classify_prompt,
            collection_run_at, collection_repeat_hours,
            pipeline_run_at, pipeline_repeat_hours,
            hh_collection_run_at, hh_collection_repeat_hours,
            hh_raise_run_at, hh_raise_repeat_hours,
            hh_refresh_run_at, hh_refresh_repeat_hours,
            hh_search_queries_json
        ) VALUES (
            1, 'https://api.openai.com/v1', '', 'gpt-4o-mini', ?, ?,
            '00:05', 1, '10:00', NULL,
            '08:00', NULL, '07:00', NULL, '12:00', NULL,
            '[]'
        );
        """,
        (filter_prompt, classify_prompt),
    )


def seed_ai_profiles(conn: sqlite3.Connection) -> None:
    """Seed default AI provider profiles on first run.

    Imports the legacy single-provider config from ``global_settings`` as an
    "Imported" profile (active if it has a key), then always adds the OpenCode
    Go and Deepseek V4 Flash profiles so multi-provider switching is available
    out of the box. API keys for the bundled profiles are left empty for the
    operator to fill in via the web UI.
    """

    cursor = conn.cursor()
    cursor.execute("SELECT COUNT(*) FROM ai_profiles;")
    if cursor.fetchone()[0] > 0:
        return

    active_id: int | None = None

    row = cursor.execute(
        "SELECT openai_endpoint, openai_api_key, openai_model "
        "FROM global_settings WHERE id = 1;"
    ).fetchone()
    if row and row["openai_endpoint"]:
        cursor.execute(
            "INSERT INTO ai_profiles (name, endpoint, api_key, model, is_active) "
            "VALUES (?, ?, ?, ?, 0);",
            (
                "Imported",
                row["openai_endpoint"],
                row["openai_api_key"],
                row["openai_model"],
            ),
        )
        if row["openai_api_key"]:
            active_id = cursor.lastrowid

    defaults = [
        ("OpenCode Go", "https://opencode.ai/zen/go/v1", "deepseek-v4-flash"),
        ("Deepseek V4 Flash", "https://opencode.ai/zen/v1", "deepseek-v4-flash-free"),
    ]
    for name, endpoint, model in defaults:
        cursor.execute(
            "INSERT INTO ai_profiles (name, endpoint, api_key, model, is_active) "
            "VALUES (?, ?, ?, ?, 0);",
            (name, endpoint, "", model),
        )
        if active_id is None:
            active_id = cursor.lastrowid

    if active_id is not None:
        cursor.execute(
            "UPDATE ai_profiles SET is_active = 1 WHERE id = ?;", (active_id,)
        )


def _migrate_global_settings_columns(conn: sqlite3.Connection) -> None:
    cursor = conn.cursor()
    cursor.execute("PRAGMA table_info(global_settings);")
    columns = {row[1] for row in cursor.fetchall()}
    if not columns:
        return
    cols = [
        ("collection_run_at", "TEXT NOT NULL DEFAULT '00:05'"),
        ("collection_repeat_hours", "INTEGER"),
        ("pipeline_run_at", "TEXT NOT NULL DEFAULT '10:00'"),
        ("pipeline_repeat_hours", "INTEGER"),
        ("hh_collection_run_at", "TEXT NOT NULL DEFAULT '08:00'"),
        ("hh_collection_repeat_hours", "INTEGER"),
        ("hh_raise_run_at", "TEXT NOT NULL DEFAULT '07:00'"),
        ("hh_raise_repeat_hours", "INTEGER"),
        ("hh_refresh_run_at", "TEXT NOT NULL DEFAULT '12:00'"),
        ("hh_refresh_repeat_hours", "INTEGER"),
        ("hh_search_queries_json", "TEXT NOT NULL DEFAULT '[]'"),
    ]
    for name, defn in cols:
        if name not in columns:
            conn.execute(f"ALTER TABLE global_settings ADD COLUMN {name} {defn};")


def _migrate_ads_columns(conn: sqlite3.Connection) -> None:
    cursor = conn.cursor()
    cursor.execute("PRAGMA table_info(ads);")
    ad_columns = {row[1] for row in cursor.fetchall()}
    if not ad_columns:
        return
    if "source_fingerprint" not in ad_columns:
        conn.execute("ALTER TABLE ads ADD COLUMN source_fingerprint TEXT;")
    if "responsibilities" not in ad_columns:
        conn.execute("ALTER TABLE ads ADD COLUMN responsibilities TEXT;")
    conn.execute(
        "UPDATE ads SET source_fingerprint = fingerprint "
        "WHERE source = 'telegram' AND source_fingerprint IS NULL"
    )


def run_migrations(conn: sqlite3.Connection) -> None:
    """
    Execute all predefined schema statements inside a transaction.

    Params:
        conn: Open sqlite3 connection.
    """
    with conn:
        for stmt in _MIGRATIONS:
            conn.executescript(stmt)

        _migrate_global_settings_columns(conn)
        _migrate_ads_columns(conn)
        _migrate_hh_queries_to_global(conn)
        _migrate_hh_run_user_id(conn)
        seed_global_settings(conn)
        seed_ai_profiles(conn)


def _migrate_hh_queries_to_global(conn: sqlite3.Connection) -> None:
    """Move hh_search_queries_json from user_prefs to global_settings."""
    cursor = conn.cursor()

    # 1. Ensure global_settings has the column
    cursor.execute("PRAGMA table_info(global_settings);")
    global_cols = {row[1] for row in cursor.fetchall()}
    if "hh_search_queries_json" not in global_cols:
        conn.execute(
            "ALTER TABLE global_settings ADD COLUMN "
            "hh_search_queries_json TEXT NOT NULL DEFAULT '[]';"
        )

    # 2. If user_prefs still has hh_search_queries_json, migrate the data
    cursor.execute("PRAGMA table_info(user_prefs);")
    prefs_cols = {row[1] for row in cursor.fetchall()}
    if "hh_search_queries_json" in prefs_cols:
        cursor.execute(
            "SELECT hh_search_queries_json FROM global_settings WHERE id = 1;"
        )
        global_row = cursor.fetchone()

        # If global settings has default '[]', let's migrate from user_prefs
        if not global_row or global_row[0] == "[]":
            # Select the queries from approved me user first, otherwise any user
            cursor.execute("""
                SELECT p.hh_search_queries_json
                FROM user_prefs p
                JOIN users u ON p.telegram_id = u.telegram_id
                WHERE u.is_me = 1 AND u.status = 'approved'
                LIMIT 1;
            """)
            row = cursor.fetchone()
            if not row:
                cursor.execute("SELECT hh_search_queries_json FROM user_prefs LIMIT 1;")
                row = cursor.fetchone()

            if row and row[0] and row[0] != "[]":
                conn.execute(
                    "UPDATE global_settings SET hh_search_queries_json = ? "
                    "WHERE id = 1;",
                    (row[0],),
                )

        # Drop the column from user_prefs to keep the database clean
        try:
            conn.execute("ALTER TABLE user_prefs DROP COLUMN hh_search_queries_json;")
        except sqlite3.OperationalError:
            pass


def _migrate_hh_run_user_id(conn: sqlite3.Connection) -> None:
    """Add user_id to existing HH run tables and enforce non-null future writes."""
    cursor = conn.cursor()
    tables = ("hh_collection_runs", "hh_raise_runs", "hh_refresh_runs")
    for table in tables:
        cursor.execute(f"PRAGMA table_info({table});")
        columns = {row[1] for row in cursor.fetchall()}
        if not columns or "user_id" in columns:
            continue
        conn.execute(f"ALTER TABLE {table} ADD COLUMN user_id INTEGER;")
        me_row = cursor.execute(
            "SELECT telegram_id FROM users WHERE is_me = 1 AND status = 'approved';"
        ).fetchone()
        if me_row:
            conn.execute(
                f"UPDATE {table} SET user_id = ? WHERE user_id IS NULL;",
                (me_row[0],),
            )
        trigger_prefix = table.replace("_", "_")
        conn.execute(
            f"""
            CREATE TRIGGER IF NOT EXISTS trg_{trigger_prefix}_insert_user_id
            BEFORE INSERT ON {table}
            FOR EACH ROW
            WHEN NEW.user_id IS NULL
            BEGIN
                SELECT RAISE(ABORT, 'user_id is required');
            END;
            """
        )
        conn.execute(
            f"""
            CREATE TRIGGER IF NOT EXISTS trg_{trigger_prefix}_update_user_id
            BEFORE UPDATE ON {table}
            FOR EACH ROW
            WHEN NEW.user_id IS NULL
            BEGIN
                SELECT RAISE(ABORT, 'user_id is required');
            END;
            """
        )
        conn.execute(
            f"CREATE INDEX IF NOT EXISTS idx_{table}_user_id ON {table}(user_id, id);"
        )
