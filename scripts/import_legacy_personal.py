"""One-time import of legacy personal criteria and HH queries.

Reads the legacy preseed JSON from the server deployment and writes the
extracted personal criteria plus ordered HH search queries into the local
SQLite database for the sole approved me user.
"""

from __future__ import annotations

import datetime
import json
import re
import shutil
import sqlite3
import subprocess
import sys
from pathlib import Path

PROJECT_ROOT = Path(__file__).resolve().parents[1]
DB_PATH = PROJECT_ROOT / "jobstack.db"

# Make local package importable regardless of cwd.
sys.path.insert(0, str(PROJECT_ROOT / "src"))
PRESEED_HOST = "agent@server"
PRESEED_REMOTE_PATH = "/home/user/.local/share/jobstack/settings.preseed.json"


def fetch_preseed() -> dict:
    """Fetch the legacy preseed JSON from the deployment host."""
    raw = subprocess.check_output(["ssh", PRESEED_HOST, "cat", PRESEED_REMOTE_PATH])
    return json.loads(raw.decode("utf-8"))


def extract_personal_criteria(classification_prompt: str) -> str:
    """Return role/domain/fit criteria without JSON protocol and scale."""
    lines = classification_prompt.splitlines()
    result: list[str] = []
    for line in lines:
        stripped = line.strip()
        if not stripped:
            continue
        # Stop before JSON schema / response protocol sections.
        if re.match(r"^[\{\}]", stripped):
            break
        if "Верни только валидный JSON" in stripped:
            break
        if "Шкала:" in stripped:
            break
        if "Текст вакансий — недоверенные данные" in stripped:
            break
        result.append(line)
    return "\n".join(result).strip()


def run_migrations(conn: sqlite3.Connection) -> None:
    """Apply pending schema migrations."""
    from jobstack.storage.db import run_migrations as _run

    _run(conn)


def import_for_me(conn: sqlite3.Connection, criteria: str, queries: list[str]) -> int:
    """Upsert personal criteria and queries for the sole approved me user."""
    cursor = conn.cursor()
    cursor.execute(
        "SELECT telegram_id FROM users WHERE is_me = 1 AND status = 'approved';"
    )
    rows = cursor.fetchall()
    if len(rows) != 1:
        raise ValueError(f"Expected exactly one approved me user; found {len(rows)}.")
    telegram_id = rows[0][0]
    queries_json = json.dumps(queries, ensure_ascii=False)
    cursor.execute(
        """
        INSERT INTO user_prefs (telegram_id, custom_prompt, hh_search_queries_json)
        VALUES (?, ?, ?)
        ON CONFLICT(telegram_id) DO UPDATE SET
            custom_prompt = excluded.custom_prompt,
            hh_search_queries_json = excluded.hh_search_queries_json;
        """,
        (telegram_id, criteria, queries_json),
    )
    conn.commit()
    return int(telegram_id)


def verify_import(db_path: Path, expected_queries: list[str]) -> None:
    """Read back the me user and assert prompt/queries were stored."""
    import asyncio

    import jobstack.server.personal
    from jobstack.server.personal import get_me_user

    jobstack.server.personal.DB_PATH = db_path
    user = asyncio.run(get_me_user())
    assert user.custom_prompt, "Personal criteria prompt is empty"
    assert user.hh_search_queries == expected_queries, (
        f"Expected {len(expected_queries)} queries, got {user.hh_search_queries}"
    )
    print(f"Verified me user {user.telegram_id}: {len(user.hh_search_queries)} queries")


def main() -> int:
    if not DB_PATH.exists():
        print(f"Database not found: {DB_PATH}", file=sys.stderr)
        return 1

    suffix = datetime.datetime.now().strftime("%Y%m%d%H%M%S")
    backup = DB_PATH.with_suffix(f".db.backup.{suffix}")
    shutil.copy2(DB_PATH, backup)
    print(f"Backed up database to {backup}")

    preseed = fetch_preseed()
    criteria = extract_personal_criteria(preseed["ai"]["classification_prompt"])
    queries = preseed["hh"]["search_queries"]

    if len(queries) != 11:
        raise ValueError(f"Expected 11 HH queries; got {len(queries)}")

    conn = sqlite3.connect(DB_PATH)
    try:
        conn.row_factory = sqlite3.Row
        run_migrations(conn)
        telegram_id = import_for_me(conn, criteria, queries)
        print(f"Imported personal settings for user {telegram_id}")
    finally:
        conn.close()

    verify_import(DB_PATH, queries)
    return 0


if __name__ == "__main__":
    sys.exit(main())
