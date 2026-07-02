# Digest Compilation Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build and deploy a context-aware, retryable pipeline that sends one ranked Telegram digest.

**Architecture:** Normalize current-run posts before persistence, classify them through a shared adaptive batch runner, repair malformed entries once, then fit ranked entries into one message. Persist every AI attempt and retry for diagnosis.

**Tech Stack:** Python 3.12, SQLite, asyncio, Telethon, aiogram, pytest.

---

## File map

- `src/jobstack/agent/batch.py`: request budgeting, adaptive split/retry.
- `src/jobstack/agent/attempts.py`: persistent structured attempt events.
- `src/jobstack/agent/prompt.py`: bounded response output.
- `src/jobstack/storage/db.py`: attempt-event schema and context setting.
- `src/jobstack/telegram/filter.py`: normalized candidates and repair.
- `src/jobstack/digest/classify.py`: classification over supplied current ads.
- `src/jobstack/digest/validate.py`: field and URL validation.
- `src/jobstack/digest/create.py`: ranked single-message renderer.
- `src/jobstack/bot/delivery.py`: one validated send, no fallback.
- `src/jobstack/server/app.py`: real 20-channel collection and current-run pipeline.
- `preseed/prompts/{filter,classification}.txt`: Russian prompts.

## Execution order

- [ ] Complete [Part 1: AI foundation](2026-07-02-digest-compilation-1.md).
- [ ] Complete [Part 2: normalization and classification](2026-07-02-digest-compilation-2.md).
- [ ] Complete [Part 3: validation and rendering](2026-07-02-digest-compilation-3.md).
- [ ] Complete [Part 4: orchestration and deployment](2026-07-02-digest-compilation-4.md).
- [ ] Run `UV_CACHE_DIR=/tmp/jobstack-uv-cache just verify`; expect all checks and coverage ≥80%.
- [ ] Inspect `git diff --check` and confirm every Markdown file is below 5 KB.

Each part uses red-green-refactor and ends in a focused commit. Do not send a live Telegram digest until Part 4's preview is valid.
