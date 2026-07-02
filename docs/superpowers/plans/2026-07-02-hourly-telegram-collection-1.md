# Hourly Telegram Collection Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Run checkpointed Telegram fetch-and-normalize hourly without overlapping collection work.

**Architecture:** A focused scheduler module reads only Telegram collection settings, waits interruptibly for the next occurrence, creates a run row, and awaits the existing runner. The runner owns one process-local lock shared by manual and scheduled calls. Part 2 covers lifespan integration and production rollout.

**Tech Stack:** Python 3.12, asyncio, croniter, SQLite, FastAPI, pytest.

---

### Task 1: Hourly defaults

**Files:** Modify `src/jobstack/storage/db.py`; test `tests/test_storage_db.py`.

- [ ] Add a failing test that migrates an empty DB and asserts `collection_run_at == "00:05"` and `collection_repeat_hours == 1` in `global_settings`.
- [ ] Run `uv run pytest tests/test_storage_db.py::test_collection_schedule_defaults_hourly -v`; expect the old `09:00`/`NULL` values.
- [ ] Change both the table defaults and `seed_global_settings` values:

```sql
collection_run_at TEXT NOT NULL DEFAULT '00:05',
collection_repeat_hours INTEGER DEFAULT 1
```

```sql
'00:05', 1, '10:00', NULL
```

- [ ] Re-run the test; expect PASS. Existing databases remain unchanged until deployment.
- [ ] Commit with `git commit -m "feat: default Telegram collection to hourly"`.

### Task 2: Interruptible Telegram scheduler

**Files:** Create `src/jobstack/server/collection_schedule.py`; create `tests/test_collection_schedule.py`.

- [ ] Write a failing unit test for `next_occurrence("00:05", 1, now)` at `12:06 UTC`; assert `13:05 UTC`. Also assert `00:04 UTC` returns `00:05 UTC`.
- [ ] Implement `cron_expression` and `next_occurrence` using the existing hour-list behavior and `croniter`:

```python
def next_occurrence(run_at: str, repeat_hours: int | None,
                    now: datetime) -> datetime:
    return croniter(cron_expression(run_at, repeat_hours), now).get_next(datetime)
```

- [ ] Add a failing async test for `run_collection_scheduler`: seed `00:05`/`1`, inject a fixed `now`, an immediate timeout waiter, and a fake runner. Assert it inserts one `collection_runs` row and awaits the fake runner with that ID.
- [ ] Implement dependency-injected scheduling:

```python
WaitUntil = Callable[[asyncio.Event, float], Awaitable[bool]]

def utc_now() -> datetime:
    return datetime.now(timezone.utc)

async def wait_until(changed: asyncio.Event, delay: float) -> bool:
    try:
        await asyncio.wait_for(changed.wait(), timeout=max(0.0, delay))
    except TimeoutError:
        return False
    return True

async def run_collection_scheduler(
    db_path: Path,
    run_collection: Callable[[int], Awaitable[None]],
    changed: asyncio.Event,
    *,
    now: Callable[[], datetime] = utc_now,
    wait: WaitUntil = wait_until,
) -> None:
```

Each loop loads only `collection_run_at` and `collection_repeat_hours`, clears
`changed`, waits until the deadline or event, recalculates after an event, and
on timeout inserts a `running` row then awaits `run_collection(run_id)`.

- [ ] Add a test where `changed` wins the first wait and timeout wins the second; update the DB schedule between waits and assert no run is created for the obsolete deadline.
- [ ] Add a cancellation test; assert `CancelledError` propagates and no run row is created.
- [ ] Run `uv run pytest tests/test_collection_schedule.py -v`; expect PASS.
- [ ] Commit with `git add src/jobstack/server/collection_schedule.py tests/test_collection_schedule.py && git commit -m "feat: schedule hourly Telegram collection"`.

### Task 3: Non-waiting overlap guard

**Files:** Modify `src/jobstack/server/app.py`; test `tests/test_bot_and_users.py`.

- [ ] Add a failing async test that acquires the collection lock, invokes `run_collection_in_background(run_id)`, and asserts the row becomes `skipped`, `completed_at` is set, and `error_message == "Collection already running"`; assert Telegram fetch is not called.
- [ ] Introduce module-level `COLLECTION_LOCK = asyncio.Lock()`. Make the public runner check `locked()` and call `_mark_collection_skipped(run_id)` without waiting; otherwise enter the lock and call a private `_run_collection(run_id)` containing the existing body.
- [ ] Run the overlap test and existing background-runner tests; expect PASS.
- [ ] Commit with `git commit -am "feat: skip overlapping Telegram collection"`.
