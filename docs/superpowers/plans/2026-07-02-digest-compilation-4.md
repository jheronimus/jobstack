# Digest Compilation Plan: Orchestration

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Run the real current-window pipeline, expose diagnostics, deploy, and verify safely.

**Architecture:** Collection uses 20 channels during tuning. Pipeline windows ads between the previous successful completion and its own start, previews before sending, and fails without an AI-produced result.

**Tech Stack:** FastAPI, SQLite, Telethon, aiogram, pytest, systemd.

---

### Task 1: Real collection and current-window compilation

**Files:** Modify `src/jobstack/server/app.py`, `src/jobstack/settings.py`, `tests/test_bot_and_users.py`, `tests/test_server.py`.

- [ ] Write failing tests asserting collection calls `fetch_jobs(..., limit_channels=20)`, normalizes before `save_normalized_ads`, and records actual counts/failure. Assert pipeline selects `added_at > previous_success AND added_at <= current_started_at`, does not catch AI errors as fallback, and stores one digest.
- [ ] Run the two test files; expect the simulated collector and fallback assertions to fail.
- [ ] Add `TELEGRAM_TEST_CHANNEL_LIMIT = int(os.getenv("TELEGRAM_TEST_CHANNEL_LIMIT", "20"))` and use it in real collection with folder `HR`, five messages per channel, raw persistence, normalization, and normalized persistence.
- [ ] Add `_load_pending_ads(conn, run_id)` with `SELECT * FROM ads WHERE added_at > COALESCE((SELECT MAX(completed_at) FROM pipeline_runs WHERE status='success' AND id < ?), '') AND added_at <= (SELECT started_at FROM pipeline_runs WHERE id=?) ORDER BY added_at, fingerprint`. Pass only those ads through classification/repair/rendering.
- [ ] Build and validate the preview in memory, send it once, then insert it into `digests`; on send failure store no digest and mark the run failed. Log summary counts and message-limit omissions.
- [ ] Update the background-run test: AI failure marks `pipeline_runs.status='failed'` and calls no bot method.
- [ ] Run tests; expect PASS. Commit `feat: orchestrate current-run digest pipeline`.

### Task 2: Full verification and live preview

**Files:** Modify `scripts/run_e2e_digest.py` only if it cannot reuse production orchestration.

- [ ] Run `UV_CACHE_DIR=/tmp/jobstack-uv-cache just verify`; expect all checks and ≥80% coverage.
- [ ] Run `rg -n "fallback|Без названия|Оригинальный текст|\*\*" src/jobstack`; only intentional validators/tests may match.
- [ ] Confirm all Markdown files are <5 KB with `find . -name '*.md' -not -path './.git/*' -exec sh -c 'test "$(wc -c < "$1")" -lt 5120' _ {} \;`.
- [ ] Stage a release with `rsync -az --exclude '.venv' --exclude '*.db' ./ server.local:/tmp/jobstack-release/`, then run `ssh server.local 'sudo -n rsync -a /tmp/jobstack-release/ /home/user/.local/src/jobstack/ && sudo -n chown -R agent:agent /home/user/.local/src/jobstack && sudo -n -u agent /home/user/.local/src/jobstack/.venv/bin/python -c "from jobstack.storage.db import get_connection,run_migrations; from jobstack.settings import DB_PATH; c=get_connection(DB_PATH); run_migrations(c); c.close()" && sudo -n systemctl restart jobstack.service'`.
- [ ] Execute a preview with `TELEGRAM_TEST_CHANNEL_LIMIT=20`; inspect one message, three section headings, extracted titles/companies, no raw excerpts, and attempt rows for every retry.
- [ ] Send the validated preview once. Confirm `systemctl is-active jobstack.service`, the pipeline run is successful, one digest row was stored, and exactly one Telegram send was logged.
- [ ] Commit any deployment-script correction separately as `fix: verify deployed digest pipeline`; do not commit runtime data or credentials.
