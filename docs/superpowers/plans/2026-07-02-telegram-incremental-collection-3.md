# Telegram Incremental Collection Plan — Orchestration and Rollout

### Task 7: Safe orchestration

**Files:** Modify `src/jobstack/server/app.py`; test `tests/test_bot_and_users.py`.

- [ ] Update the runner test to return `FetchResult(posts=[raw_post], checkpoints={1: 1}, discovered_channels=1, failed_channels=[])`. Assert existing checkpoints are passed to fetch, bootstrap cutoff is exactly 24 hours before a patched run time, checkpoints save after normalized ads, retention runs after checkpoint save, and the collection row reports success/count 1.
- [ ] Add a failing test returning one successful channel and one failed channel. Assert normalized data and the successful checkpoint persist, retention does not run, and the collection row is `failed` with the failed channel ID.
- [ ] Run both tests; expect failures against list-based orchestration.
- [ ] Implement this sequence in `run_collection_in_background`: open/migrate DB; load checkpoints; capture one UTC `started_at`; fetch with `bootstrap_since=started_at - timedelta(hours=24)`; save raw posts; normalize; save normalized ads; save proposed checkpoints; if failures exist raise an error listing IDs; otherwise prune retained data and mark success. Close the connection in `finally`.
- [ ] Log discovered/succeeded/failed channel counts plus fetched, normalized, and rejected post counts.
- [ ] Run runner tests; expect PASS. Commit Tasks 6–7 as `feat: orchestrate incremental Telegram collection`.

### Task 8: Full verification

**Files:** All changed source and tests.

- [ ] Run `rg "TELEGRAM_TEST_CHANNEL_LIMIT|limit_channels|limit_per_channel" src tests`; expect no production-limit references.
- [ ] Run `just verify`; expect Ruff, formatting, mypy, all tests, and coverage threshold to pass.
- [ ] Review `git diff --check` and `git status --short`; expect no whitespace errors and only intended files.
- [ ] Commit any verification fixes separately with a precise message.

### Task 9: HTPC backup, deploy, and reset

**Files:** No repository files; operate on `agent@server.local`.

- [ ] Create a consistent SQLite backup with Python's `sqlite3.Connection.backup` to `/home/user/.local/share/jobstack/backups/jobstack-before-telegram-reset-<UTC>.db`; verify `PRAGMA integrity_check` returns `ok`.
- [ ] Run the repository `just verify` again immediately before deployment.
- [ ] Rsync source while excluding `.venv`, `.git`, databases, coverage output, and caches; build `localhost/jobstack:latest`; then stop `jobstack.service` so reset and startup cannot race.
- [ ] In one remote SQLite transaction run:

```sql
DELETE FROM raw_telegram_posts;
DELETE FROM ads WHERE source = 'telegram';
```

Assert Telegram raw/ad counts are zero and HH ad count is unchanged.

- [ ] Start `jobstack.service`, verify it is active, and verify startup migrations created an empty `telegram_channel_checkpoints` table.
- [ ] Trigger `/admin/run/collection`, poll its returned run ID, and require success. Do not trigger the digest pipeline automatically.
- [ ] Compare explicit readable `HR` channel IDs with checkpoint IDs; require one checkpoint per successfully read channel and inspect failures explicitly.
- [ ] Assert the oldest raw publication timestamp is not older than the captured 24-hour bootstrap cutoff, allowing only the single observed boundary item to be absent from storage.
- [ ] Trigger a second collection after no new messages are expected. Assert it processes zero or only genuinely newer posts and checkpoint IDs never decrease.
- [ ] Record backup path, run IDs, channel/checkpoint counts, post counts, and retention counts in the handoff.
