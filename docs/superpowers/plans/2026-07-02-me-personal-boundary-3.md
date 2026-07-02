# Me Boundary Plan: Dashboard and Runners

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Separate shared dashboard controls and execute personal jobs against captured user identity.

**Architecture:** Dashboard builds global and personal job lists separately. Run rows are the identity handoff between HTTP triggers and background tasks.

**Tech Stack:** FastAPI, Jinja2, aiosqlite, asyncio, pytest.

---

### Task 5: Shared and Me dashboard

**Files:** Modify `src/jobstack/server/app.py`, `src/jobstack/server/status.py`, `src/jobstack/server/templates/index.html`; test `tests/test_server.py`.

- [ ] Write failing tests that shared status JSON contains only AI/Telegram, Dashboard has only Telegram collection in its shared scheduler, and Me contains HH auth plus four personal jobs only when `me` exists.
- [ ] Write a failing HH status test proving `check_hh_auth(None, target, cookies)` receives cookies loaded for the selected user; no `preseed` path is used.
- [ ] Run targeted tests; expect current mixed dashboard failures.
- [ ] Remove `HH_COOKIES_PATH`. Add `/api/personal-status` returning HH state or HTTP 409 when no `me`; leave `/api/status` shared. Split template status refresh and job loops while reusing the existing controls.
- [ ] Query latest personal runs using `WHERE user_id = ? ORDER BY id DESC LIMIT 1`. Run tests; expect PASS.
- [ ] Commit: `git add src/jobstack/server tests/test_server.py && git commit -m "feat: separate shared and Me dashboard"`.

### Task 6: Captured run identity

**Files:** Modify `src/jobstack/server/app.py`; test `tests/test_bot_and_users.py` and `tests/test_server.py`.

- [ ] Write failing tests that personal trigger without `me` returns 409, all personal inserts store current user ID, and changing `me` before a background task runs does not change its cookies, prompt, queries, or delivery target.
- [ ] Run targeted tests; expect fallback user `1` and re-resolution failures.
- [ ] Change personal runner signatures to `(run_id: int, user_id: int)` or load `user_id` from the run row. Prefer the latter as the durable boundary:

```python
PERSONAL_RUN_TABLES = frozenset(
    {"pipeline_runs", "hh_collection_runs", "hh_raise_runs", "hh_refresh_runs"}
)

async def _get_run_user(table: str, run_id: int) -> int:
    if table not in PERSONAL_RUN_TABLES:
        raise ValueError("Invalid personal run table.")
    async with aiosqlite.connect(DB_PATH) as db:
        row = await (await db.execute(
            f"SELECT user_id FROM {table} WHERE id = ?", (run_id,)
        )).fetchone()
    if row is None or row[0] is None:
        raise ValueError(f"Personal run {run_id} has no user.")
    return int(row[0])
```

Trigger inserts `user_id` for pipeline and all HH tables, then schedules the runner. Runners load preferences/cookies for that ID and never call `get_me_user()`.
- [ ] Pass `hh_search_queries` to `fetch_vacancies` and `run_activity`; keep order. Filter status by user ID.
- [ ] Run `uv run pytest tests/test_server.py tests/test_bot_and_users.py -v`; expect PASS.
- [ ] Commit: `git add src/jobstack/server/app.py tests && git commit -m "fix: bind personal runs to selected user"`.
