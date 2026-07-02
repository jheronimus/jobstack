# Me Boundary Plan: Persistence and Identity

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Persist personal HH queries and bind every personal run to one approved user.

**Architecture:** SQLite enforces one selected user. A small server module returns a typed snapshot used by routes and background jobs.

**Tech Stack:** Python 3.12, SQLite, aiosqlite, pytest.

---

### Task 1: Schema invariants

**Files:** Modify `src/jobstack/storage/db.py`; test `tests/test_storage_db.py`.

- [ ] Write failing tests asserting `user_prefs.hh_search_queries_json` defaults to `[]`, each HH run insert rejects a null `user_id`, and a second `is_me=1` insert raises `sqlite3.IntegrityError`.
- [ ] Run `uv run pytest tests/test_storage_db.py -v`; expect missing columns/index failures.
- [ ] Extend `run_migrations()` to add `hh_search_queries_json TEXT NOT NULL DEFAULT '[]'` and HH `user_id` columns. Backfill existing HH rows only when one approved `me` exists. Fresh table definitions use `user_id INTEGER NOT NULL`; compatibility migrations add insert/update triggers that reject future null IDs. Add:

```sql
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_one_me
ON users(is_me) WHERE is_me = 1;
```

- [ ] Make fresh table definitions include the final columns and add indexes on `(user_id, id)` for personal run lookup. Run the migration tests; expect PASS.
- [ ] Commit: `git add src/jobstack/storage/db.py tests/test_storage_db.py && git commit -m "feat: enforce personal data ownership"`.

### Task 2: Selected-user snapshot

**Files:** Create `src/jobstack/server/personal.py`; modify `tests/conftest.py`; test `tests/test_bot_and_users.py`.

- [ ] Write failing tests for no `me`, one approved `me`, malformed query JSON, cookies present/missing, and switching `me`.
- [ ] Run `uv run pytest tests/test_bot_and_users.py -v`; expect import failure.
- [ ] Implement:

```python
@dataclass(frozen=True)
class PersonalUser:
    telegram_id: int
    telegram_name: str | None
    full_name: str | None
    custom_prompt: str
    hh_search_queries: list[str]

async def get_me_user() -> PersonalUser:
    rows = await _approved_me_rows()
    if len(rows) != 1:
        raise ValueError(f"Expected one approved me user; found {len(rows)}.")
    queries = json.loads(rows[0]["hh_search_queries_json"] or "[]")
    if not isinstance(queries, list) or not all(
        isinstance(query, str) and query.strip() for query in queries
    ):
        raise ValueError("Stored HH search queries must be non-empty strings.")
    return PersonalUser(**_personal_values(rows[0], queries))

async def get_hh_cookies(user_id: int) -> list[dict[str, Any]]:
    raw = await _hh_cookie_json(user_id)
    cookies = json.loads(raw)
    if not isinstance(cookies, list):
        raise ValueError("Stored HH cookies must be a JSON list.")
    return cookies
```

Implement `_approved_me_rows`, `_personal_values`, and `_hh_cookie_json` in the same module with parameterized aiosqlite queries; missing cookies raise `ValueError` without logging contents.
- [ ] Patch `jobstack.server.personal.DB_PATH` in the isolation fixture. Run targeted tests; expect PASS.
- [ ] Replace app-local `_get_me_user`/`_get_hh_cookies` consumers with imports only after their caller tests are updated in Part 3.
- [ ] Commit: `git add src/jobstack/server/personal.py tests/conftest.py tests/test_bot_and_users.py && git commit -m "feat: resolve selected user from database"`.
