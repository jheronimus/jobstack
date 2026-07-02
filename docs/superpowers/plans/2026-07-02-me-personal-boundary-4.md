# Me Boundary Plan: HH Evidence and Import

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Verify multi-resume behavior, import legacy personal data, and pass the full quality gate.

**Architecture:** Raise automation reports observable button states without bypassing HH cooldowns. Legacy values are written once to the selected user's database row.

**Tech Stack:** Selenium, SQLite, SSH, pytest, Ruff, mypy.

---

### Task 7: Multiple resume controls

**Files:** Modify `src/jobstack/headhunter/raise.py` and `src/jobstack/server/app.py`; test `tests/test_headhunter.py` and `tests/test_bot_and_users.py`.

- [ ] Write failing tests with two simultaneously actionable controls and assert both unique resume keys are clicked and counted. Add a cooldown-only case returning zero without clicks.
- [ ] Run `uv run pytest tests/test_headhunter.py -v`; expect the multi-control simulation to expose any stale/reload defect.
- [ ] Introduce a frozen result for runner logs and status messages:

```python
@dataclass(frozen=True)
class RaiseResult:
    discovered: int
    actionable: int
    raised: int
```

Reload after a successful click, rediscover controls, de-duplicate stable resume keys, and verify no previously actionable key remains. Do not wait for or bypass cooldown text.
- [ ] Persist `raised`; include discovered/actionable counts in the run message or logs without résumé titles. Run HH and runner tests; expect PASS.
- [ ] Commit: `git add src/jobstack/headhunter/raise.py src/jobstack/server/app.py tests && git commit -m "fix: verify all actionable HH resumes"`.

### Task 8: Import and final verification

**Files:** Modify tests only if verification finds a regression; update `docs/ARCHITECTURE.md` only if it remains below 5 KB.

- [ ] Read the legacy values from `agent@server:/home/user/.local/share/jobstack/settings.preseed.json`. Confirm the 11 ordered queries begin `product manager`, `product owner`, `продакт-менеджер` and end `контент-маркетинг`.
- [ ] Extract only role/domain/fit criteria from `ai.classification_prompt`; exclude JSON schema, response protocol, and prompt-injection instructions. Review the resulting text before writing.
- [ ] After schema deployment, back up the target SQLite file. In one transaction resolve the sole approved `me` and upsert `custom_prompt` plus `hh_search_queries_json`; abort unless exactly one row matches. Do not embed a Telegram ID in code or command output.
- [ ] Read the row back through `get_me_user()` and assert query count is 11 and the prompt is non-empty. Switch `me` in an isolated test database and prove the UI/runners switch data.
- [ ] Run `just verify`; expect success. Run `git diff --check` and Markdown byte checks; expect clean output and every `.md` below 5120 bytes.
- [ ] Commit any final test/doc correction with a focused message; otherwise leave the verified implementation commits unchanged.
