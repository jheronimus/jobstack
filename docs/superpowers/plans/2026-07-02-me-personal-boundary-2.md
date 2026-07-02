# Me Boundary Plan: Personal UI

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a conditional Personal tab that edits only the current `me` user's targeting data.

**Architecture:** Server-rendered routes load the selected user for every request. A hidden user ID rejects stale submissions after a selection change.

**Tech Stack:** FastAPI, Jinja2, HTML/CSS, pytest TestClient.

---

### Task 3: Current navigation context

**Files:** Modify `src/jobstack/server/personal.py`, `src/jobstack/server/app.py`, `src/jobstack/server/users.py`, templates `index.html` and `users.html`; test `tests/test_server.py` and `tests/test_bot_and_users.py`.

- [ ] Run `npx -y modern-web-guidance@latest search "server rendered navigation tabs accessible form textarea"`, retrieve the best matching guide, and apply its accessibility rules without adding a dependency.
- [ ] Write failing route tests: Personal appears after Users only with approved `me`; it is absent without one; `/admin/personal` returns 404 without one.
- [ ] Run the named tests; expect missing-link/route failures.
- [ ] Add `get_optional_me_user()` that returns `None` only for no selected user. Supply `me_user` to dashboard/users templates and register `personal.router` in the app. Render navigation in this order: Dashboard, AI Settings where applicable, Users, then conditional Personal.
- [ ] Run route tests; expect PASS. Commit: `git add src/jobstack/server tests && git commit -m "feat: expose conditional Personal navigation"`.

### Task 4: Personal read and save

**Files:** Create `src/jobstack/server/templates/personal.html`; modify `src/jobstack/server/personal.py` and `src/jobstack/server/static/style.css`; test `tests/test_server.py`.

- [ ] Write failing tests that GET displays identity/prompt/ordered queries and POST upserts prompt plus trimmed non-empty query lines.
- [ ] Add a stale-submit test: render user 10, switch `me` to 20, POST `telegram_id=10`, expect HTTP 409 and no row changes.
- [ ] Run targeted tests; expect 404/missing-template failures.
- [ ] Implement routes:

```python
@router.get("/admin/personal", response_class=HTMLResponse)
async def personal_page(request: Request) -> HTMLResponse:
    user = await get_optional_me_user()
    if user is None:
        raise HTTPException(404, "No approved me user.")
    return templates.TemplateResponse(
        request=request, name="personal.html", context={"me_user": user}
    )

@router.post("/admin/personal")
async def save_personal(
    request: Request,
    telegram_id: int = Form(...),
    custom_prompt: str = Form(""),
    hh_search_queries: str = Form(""),
) -> RedirectResponse:
    queries = [line.strip() for line in hh_search_queries.splitlines() if line.strip()]
    await update_current_me_preferences(telegram_id, custom_prompt.strip(), queries)
    return RedirectResponse(
        f"{request.scope.get('root_path', '')}/admin/personal", status_code=303
    )
```

`update_current_me_preferences` compares submitted/current IDs inside one write transaction, raises HTTP 409 on mismatch, and upserts JSON with `ensure_ascii=False`. Use labelled textareas, save button, and escaped Jinja output.
- [ ] Run `uv run pytest tests/test_server.py tests/test_bot_and_users.py -v`; expect PASS.
- [ ] Commit: `git add src/jobstack/server tests && git commit -m "feat: edit selected user preferences"`.
