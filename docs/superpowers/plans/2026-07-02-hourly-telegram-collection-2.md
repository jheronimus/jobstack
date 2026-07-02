# Hourly Telegram Collection Plan — Lifespan and Rollout

### Task 4: Lifespan integration and schedule reload

**Files:** Modify `src/jobstack/server/app.py`; test `tests/test_server.py`.

- [ ] Add a failing endpoint test: POST a collection schedule update and assert `COLLECTION_SCHEDULE_CHANGED.is_set()`; update an HH schedule and assert it remains clear.
- [ ] Define `COLLECTION_SCHEDULE_CHANGED = asyncio.Event()`. In `update_schedule`, set it only when `kind == "collection"` after the DB commit.
- [ ] Add a lifespan test patching `run_collection_scheduler` with a coroutine that records startup and cancellation. Assert entering lifespan starts it and leaving lifespan cancels and awaits it.
- [ ] In lifespan, create `collection_scheduler_task` after migrations:

```python
collection_scheduler_task = asyncio.create_task(
    run_collection_scheduler(
        DB_PATH, run_collection_in_background, COLLECTION_SCHEDULE_CHANGED
    )
)
```

Cancel and await it in `finally`, handling only `asyncio.CancelledError`.
- [ ] Import `cron_expression` into `app.py` and keep `cron_from_schedule` as a compatibility wrapper used by the dashboard tests.
- [ ] Run `uv run pytest tests/test_server.py tests/test_bot_and_users.py tests/test_collection_schedule.py -q`; expect PASS.
- [ ] Commit with `git commit -am "feat: run Telegram scheduler with the app"` plus the new test file if not already tracked.

### Task 5: Local verification

**Files:** All changed source, tests, and docs.

- [ ] Run `uv run ruff format src tests`.
- [ ] Run `just verify`; require all tests, mypy, Ruff, and coverage to pass.
- [ ] Run `git diff --check`, `git status --short`, and inspect commits since `cd48679`; expect only intended changes and a clean tree after commits.

### Task 6: HTPC deployment and live proof

**Files:** No repository changes; operate on `agent@server.local`.

- [ ] Create a consistent SQLite backup in `/home/user/.local/share/jobstack/backups/` and require `PRAGMA integrity_check == "ok"`.
- [ ] Rsync while excluding `.git`, `.venv`, `.env`, databases, caches, and coverage; build `localhost/jobstack:latest`.
- [ ] Stop the service, transactionally update only:

```sql
UPDATE global_settings
SET collection_run_at = '00:05', collection_repeat_hours = 1
WHERE id = 1;
```

Start the service and require it active. Confirm all digest and HH schedule fields are byte-for-byte unchanged from the pre-update snapshot.

- [ ] For live proof, temporarily set collection to the next UTC minute through `/admin/schedule/collection`, wait for a scheduler-created `running` row, then manually POST `/admin/run/collection`. Assert the manual row becomes `skipped` with `Collection already running` and the scheduled row reaches success.
- [ ] Restore `00:05`/`1` through the schedule endpoint. Verify the displayed next run, service status, checkpoint count, latest successful collection, and `PRAGMA integrity_check`.
- [ ] Report backup path, scheduled and skipped run IDs, post count, final schedule, and verification evidence. Do not trigger the digest pipeline.
