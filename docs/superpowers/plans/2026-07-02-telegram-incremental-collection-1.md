# Telegram Incremental Collection Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Collect every new Telegram message across all `HR` channels with durable per-channel checkpoints and bounded storage.

**Architecture:** SQLite owns checkpoints and retention. The Telethon adapter returns posts plus proposed high-water marks; orchestration advances marks only after normalization succeeds. Parts 2 and 3 continue this plan.

**Tech Stack:** Python 3.12, Telethon, SQLite, pytest, aiosqlite.

---

### Task 1: Checkpoint schema

**Files:** Modify `src/jobstack/storage/db.py`; test `tests/test_storage_db.py`.

- [ ] Add a failing assertion in `test_run_migrations`:

```python
checkpoint_columns = {
    row[1]
    for row in conn.execute("PRAGMA table_info(telegram_channel_checkpoints)")
}
assert checkpoint_columns == {"channel_id", "last_message_id", "updated_at"}
```

- [ ] Run `uv run pytest tests/test_storage_db.py::test_run_migrations -v`; expect failure because the table is absent.
- [ ] Add this idempotent `_MIGRATIONS` statement:

```sql
CREATE TABLE IF NOT EXISTS telegram_channel_checkpoints (
    channel_id INTEGER PRIMARY KEY,
    last_message_id INTEGER NOT NULL,
    updated_at TEXT NOT NULL
);
```

- [ ] Re-run the test; expect PASS.
- [ ] Commit: `git commit -am "feat: add Telegram channel checkpoints"`.

### Task 2: Checkpoint persistence

**Files:** Modify `src/jobstack/telegram/store.py`; test `tests/test_telegram_store.py`.

- [ ] Write `test_load_and_save_channel_checkpoints`. Create a migrated DB, assert the initial load is `{}`, save `{10: 123, 20: 456}` at `2026-07-02T12:00:00+00:00`, then assert the same mapping. Save `{10: 124}` and assert channel 10 advances while channel 20 remains.
- [ ] Run that test; expect import failure for the missing functions.
- [ ] Add:

```python
def load_channel_checkpoints(conn: sqlite3.Connection) -> dict[int, int]:
    rows = conn.execute(
        "SELECT channel_id, last_message_id FROM telegram_channel_checkpoints"
    )
    return {int(row[0]): int(row[1]) for row in rows}

def save_channel_checkpoints(
    conn: sqlite3.Connection, checkpoints: dict[int, int], updated_at: str
) -> None:
    rows = [(channel_id, message_id, updated_at)
            for channel_id, message_id in checkpoints.items()]
    with conn:
        conn.executemany(
            """INSERT INTO telegram_channel_checkpoints
               (channel_id, last_message_id, updated_at) VALUES (?, ?, ?)
               ON CONFLICT(channel_id) DO UPDATE SET
                 last_message_id=MAX(last_message_id, excluded.last_message_id),
                 updated_at=excluded.updated_at""",
            rows,
        )
```

- [ ] Run `uv run pytest tests/test_telegram_store.py -v`; expect PASS.
- [ ] Commit the store and test files with message `feat: persist Telegram checkpoints`.

### Task 3: Retention

**Files:** Modify `src/jobstack/telegram/store.py`; test `tests/test_telegram_store.py`.

- [ ] Write `test_prune_retained_data` with rows immediately before, on, and after cutoffs. Assert raw Telegram rows older than 7 days, all-source ads older than 90 days, and AI attempts older than 30 days are deleted; boundary/new rows, checkpoints, runs, and digests remain.
- [ ] Run the test; expect import failure for `prune_retained_data`.
- [ ] Implement one transaction using explicit cutoffs:

```python
def prune_retained_data(conn: sqlite3.Connection, now: datetime) -> None:
    cutoffs = (now - timedelta(days=7), now - timedelta(days=90),
               now - timedelta(days=30))
    with conn:
        conn.execute("DELETE FROM raw_telegram_posts WHERE fetched_at < ?",
                     (cutoffs[0].isoformat(),))
        conn.execute("DELETE FROM ads WHERE added_at < ?", (cutoffs[1].isoformat(),))
        conn.execute("DELETE FROM ai_attempts WHERE created_at < ?",
                     (cutoffs[2].isoformat(),))
```

- [ ] Run `uv run pytest tests/test_telegram_store.py -v`; expect PASS.
- [ ] Commit with message `feat: bound collection data retention`.
