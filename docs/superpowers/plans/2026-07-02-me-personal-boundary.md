# Me and Personal Boundary Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make the selected `me` user the database-backed boundary for personal settings, HH access, job execution, and status.

**Architecture:** Shared dashboard concerns remain in `server.app`; a focused `server.personal` module owns selected-user reads and edits. Personal runs capture `user_id` at creation and all later work and status queries use that captured identity.

**Tech Stack:** Python 3.12, FastAPI, Jinja2, SQLite/aiosqlite, Selenium, pytest.

---

## File map

- `src/jobstack/storage/db.py`: preference/run migrations and sole-`me` index.
- `src/jobstack/server/personal.py`: selected-user model, queries, and form routes.
- `src/jobstack/server/app.py`: shared/Me dashboard, status, run orchestration.
- `src/jobstack/server/templates/{index,users,personal}.html`: navigation and forms.
- `src/jobstack/server/static/style.css`: shared navigation/form presentation.
- `src/jobstack/headhunter/raise.py`: multi-control result evidence.
- `tests/`: migration, route, runner, status, and HH regressions.

## Execution order

- [ ] Complete [Part 1: persistence and identity](2026-07-02-me-personal-boundary-1.md).
- [ ] Complete [Part 2: Personal UI](2026-07-02-me-personal-boundary-2.md).
- [ ] Complete [Part 3: dashboard and runners](2026-07-02-me-personal-boundary-3.md).
- [ ] Complete [Part 4: HH evidence, import, verification](2026-07-02-me-personal-boundary-4.md).
- [ ] Run `just verify`; expect every check to pass and coverage to remain at least 80%.
- [ ] Run `git diff --check` and `find . -name '*.md' -not -path './.git/*' -exec wc -c {} +`; confirm no repository Markdown file exceeds 5 KB.

Use strict red-green-refactor for every behavior. Do not print HH cookies or API keys during tests, import, or deployment.
