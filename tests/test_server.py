"""Unit tests for the FastAPI admin server application."""

from __future__ import annotations

import asyncio
import sqlite3
import time
from unittest.mock import AsyncMock, MagicMock, patch

import pytest
from fastapi.testclient import TestClient


def test_index_page() -> None:
    """Test that index page renders successfully and contains seeded config."""
    from jobstack.server.app import app

    client = TestClient(app)
    response = client.get("/")
    assert response.status_code == 200
    assert "Jobstack Admin" in response.text
    assert "gpt-4o-mini" in response.text


def test_jobstack_subpath_middleware() -> None:
    """Test that the app serves under the /jobstack/ prefix via ASGI middleware."""
    from jobstack.server.app import app

    client = TestClient(app)
    # Prefixed pages resolve to root-level routes.
    for path in ("/jobstack/", "/jobstack/admin/users", "/jobstack/static/style.css"):
        response = client.get(path)
        assert response.status_code == 200, f"{path} -> {response.status_code}"
    # A bare prefix redirects to the trailing-slash form under the prefix.
    response = client.get("/jobstack", follow_redirects=False)
    assert response.status_code == 307
    assert response.headers["location"].endswith("/jobstack/")
    # The HTML renders root_path-prefixed URLs.
    response = client.get("/jobstack/")
    assert "/jobstack/static/style.css" in response.text
    # A redirect from a prefixed route keeps the prefix in Location.
    response = client.post(
        "/jobstack/settings",
        data={"filter_prompt": "a", "classify_prompt": "b"},
        follow_redirects=False,
    )
    assert response.status_code == 303
    assert response.headers["location"].startswith("/jobstack/")
    # Non-prefixed paths also resolve (root_path is advertised, not enforced).
    response = client.get("/api/status")
    assert response.status_code == 200


def test_save_settings() -> None:
    """Test that POST to /settings updates prompt values in the database."""
    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    client = TestClient(app)
    payload = {
        "filter_prompt": "Filter test prompt",
        "classify_prompt": "Classify test prompt",
    }
    response = client.post("/settings", data=payload, follow_redirects=False)
    assert response.status_code == 303  # RedirectResponse status

    # Verify updated row in DB
    conn = sqlite3.connect(DB_PATH)
    conn.row_factory = sqlite3.Row
    cursor = conn.cursor()
    cursor.execute("SELECT * FROM global_settings WHERE id = 1;")
    row = cursor.fetchone()
    conn.close()

    assert row is not None
    assert row["filter_prompt"] == "Filter test prompt"
    assert row["classify_prompt"] == "Classify test prompt"


def test_save_ai_profile_creates_inactive() -> None:
    """Test that POST to /admin/ai-profiles inserts a profile (not activated)."""
    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    client = TestClient(app)
    payload = {
        "name": "Test Provider",
        "endpoint": "https://api.test.ai/v1",
        "model": "test-model-large",
        "api_key": "testkey-123",
    }
    response = client.post("/admin/ai-profiles", data=payload, follow_redirects=False)
    assert response.status_code == 303

    conn = sqlite3.connect(DB_PATH)
    conn.row_factory = sqlite3.Row
    row = conn.execute(
        "SELECT * FROM ai_profiles WHERE name = 'Test Provider';"
    ).fetchone()
    conn.close()

    assert row is not None
    assert row["endpoint"] == "https://api.test.ai/v1"
    assert row["api_key"] == "testkey-123"
    assert row["model"] == "test-model-large"
    assert row["is_active"] == 0


def test_edit_ai_profile_preserves_key() -> None:
    """Test that editing a profile without a key keeps the stored key."""
    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    client = TestClient(app)
    client.post(
        "/admin/ai-profiles",
        data={
            "name": "Keep Key",
            "endpoint": "https://a.test/v1",
            "model": "m1",
            "api_key": "secret-key-123",
        },
        follow_redirects=False,
    )

    conn = sqlite3.connect(DB_PATH)
    conn.row_factory = sqlite3.Row
    pid = conn.execute(
        "SELECT id FROM ai_profiles WHERE name = 'Keep Key';"
    ).fetchone()["id"]
    conn.close()

    # Edit without supplying a key; key must be preserved.
    client.post(
        "/admin/ai-profiles",
        data={
            "profile_id": str(pid),
            "name": "Keep Key",
            "endpoint": "https://b.test/v1",
            "model": "m2",
            "api_key": "",
        },
        follow_redirects=False,
    )

    conn = sqlite3.connect(DB_PATH)
    conn.row_factory = sqlite3.Row
    row = conn.execute(
        "SELECT endpoint, model, api_key FROM ai_profiles WHERE id = ?;", (pid,)
    ).fetchone()
    conn.close()
    assert row["endpoint"] == "https://b.test/v1"
    assert row["model"] == "m2"
    assert row["api_key"] == "secret-key-123"


def test_activate_ai_profile_switches_single_active() -> None:
    """Test that activating a profile deactivates all others."""
    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    client = TestClient(app)
    client.post(
        "/admin/ai-profiles",
        data={"name": "First", "endpoint": "https://a.test/v1", "model": "m1"},
        follow_redirects=False,
    )
    client.post(
        "/admin/ai-profiles",
        data={"name": "Second", "endpoint": "https://b.test/v1", "model": "m2"},
        follow_redirects=False,
    )

    conn = sqlite3.connect(DB_PATH)
    conn.row_factory = sqlite3.Row
    second_id = conn.execute(
        "SELECT id FROM ai_profiles WHERE name = 'Second';"
    ).fetchone()["id"]
    conn.close()

    response = client.post(
        f"/admin/ai-profiles/{second_id}/activate", follow_redirects=False
    )
    assert response.status_code == 303

    conn = sqlite3.connect(DB_PATH)
    conn.row_factory = sqlite3.Row
    rows = conn.execute("SELECT name, is_active FROM ai_profiles;").fetchall()
    conn.close()
    active = [r["name"] for r in rows if r["is_active"] == 1]
    assert active == ["Second"]


@patch("jobstack.server.app.check_ai_accessible", new_callable=AsyncMock)
@patch("jobstack.server.app.check_telegram_authenticated", new_callable=AsyncMock)
@patch("jobstack.server.app.check_hh_authenticated", new_callable=AsyncMock)
def test_api_status(mock_hh: AsyncMock, mock_tg: AsyncMock, mock_ai: AsyncMock) -> None:
    """Test that shared API status checks run and return expected JSON response."""
    mock_ai.return_value = (True, "Mock AI success")
    mock_tg.return_value = (False, "Mock TG unauthorized")

    from jobstack.server.app import app

    client = TestClient(app)
    response = client.get("/api/status")
    assert response.status_code == 200

    data = response.json()
    assert data["ai"]["ok"] is True
    assert data["ai"]["message"] == "Mock AI success"
    assert data["telegram"]["ok"] is False
    assert data["telegram"]["message"] == "Mock TG unauthorized"
    assert "hh" not in data


def test_api_jobs_status() -> None:
    """Test that per-job status rows mirror the dashboard (kind, status, next run)."""
    from jobstack.server.app import app

    client = TestClient(app)
    response = client.get("/api/jobs-status")
    assert response.status_code == 200

    data = response.json()
    assert set(data) == {"shared", "me"}
    kinds = [row["kind"] for row in data["shared"] + data["me"]]
    assert "collection" in kinds
    assert set(kinds) <= {
        "collection",
        "hh_collection",
        "pipeline",
        "hh_raise",
        "hh_refresh",
    }
    for row in data["shared"] + data["me"]:
        assert {"kind", "label", "status", "message", "next_run", "run_id"} <= set(row)
        assert row["status"] in {"success", "failed", "running", "—"}


@pytest.mark.anyio
async def test_check_ai_accessible_empty_key() -> None:
    """Test that check_ai_accessible returns False for an empty API key."""
    from jobstack.server.status import check_ai_accessible

    ok, msg = await check_ai_accessible("", "https://api.openai.com/v1", "gpt-4")
    assert ok is False
    assert "empty" in msg.lower()


@pytest.mark.anyio
@patch("jobstack.server.status.execute_prompt", new_callable=AsyncMock)
async def test_check_ai_accessible_success(mock_execute: AsyncMock) -> None:
    """Test that check_ai_accessible returns True on successful API execution."""
    mock_execute.return_value = "OK"
    from jobstack.server.status import check_ai_accessible

    ok, msg = await check_ai_accessible("testkey", "https://api.openai.com/v1", "gpt-4")
    assert ok is True
    assert msg == "Accessible"


@pytest.mark.anyio
@patch("jobstack.server.status.execute_prompt", new_callable=AsyncMock)
async def test_check_ai_accessible_error(mock_execute: AsyncMock) -> None:
    """Test that check_ai_accessible returns False and error message on API failure."""
    mock_execute.side_effect = RuntimeError("Endpoint error")
    from jobstack.server.status import check_ai_accessible

    ok, msg = await check_ai_accessible("testkey", "https://api.openai.com/v1", "gpt-4")
    assert ok is False
    assert "Endpoint error" in msg


@pytest.mark.anyio
async def test_check_telegram_authenticated_missing_env() -> None:
    """Test check_telegram_authenticated when API configurations are missing."""
    from jobstack.server.status import check_telegram_authenticated

    with patch("jobstack.server.status.TELEGRAM_API_ID", 0):
        ok, msg = await check_telegram_authenticated()
        assert ok is False
        assert "not configured" in msg.lower()


@pytest.mark.anyio
@patch("jobstack.server.status.get_shared_client")
async def test_check_telegram_authenticated_success(
    mock_get_client: AsyncMock,
) -> None:
    """Test check_telegram_authenticated when the shared client is authorized."""
    mock_client = AsyncMock()
    mock_client.is_user_authorized.return_value = True
    mock_get_client.return_value = mock_client

    from jobstack.server.status import check_telegram_authenticated

    with (
        patch("jobstack.server.status.TELEGRAM_API_ID", 12345),
        patch("jobstack.server.status.TELEGRAM_API_HASH", "hash"),
    ):
        ok, msg = await check_telegram_authenticated()
        assert ok is True
        assert msg == "Authenticated"
        mock_client.is_user_authorized.assert_awaited_once()
        mock_get_client.assert_called_once()


@pytest.mark.anyio
@patch("jobstack.server.status.get_shared_client")
async def test_check_telegram_authenticated_unauthorized(
    mock_get_client: AsyncMock,
) -> None:
    """Test check_telegram_authenticated when the user is unauthorized."""
    mock_client = AsyncMock()
    mock_client.is_user_authorized.return_value = False
    mock_get_client.return_value = mock_client

    from jobstack.server.status import check_telegram_authenticated

    with (
        patch("jobstack.server.status.TELEGRAM_API_ID", 12345),
        patch("jobstack.server.status.TELEGRAM_API_HASH", "hash"),
    ):
        ok, msg = await check_telegram_authenticated()
        assert ok is False
        assert "Authorized session not found" in msg


@pytest.mark.anyio
@patch("jobstack.server.status.get_shared_client")
async def test_check_telegram_authenticated_not_connected(
    mock_get_client: AsyncMock,
) -> None:
    """Test check_telegram_authenticated when no shared client is connected."""
    mock_get_client.return_value = None

    from jobstack.server.status import check_telegram_authenticated

    with (
        patch("jobstack.server.status.TELEGRAM_API_ID", 12345),
        patch("jobstack.server.status.TELEGRAM_API_HASH", "hash"),
    ):
        ok, msg = await check_telegram_authenticated()
        assert ok is False
        assert "not connected" in msg.lower()


@pytest.mark.anyio
@patch("jobstack.server.status.get_shared_client")
async def test_check_telegram_authenticated_exception(
    mock_get_client: AsyncMock,
) -> None:
    """Test check_telegram_authenticated handles client errors gracefully."""
    mock_client = AsyncMock()
    mock_client.is_user_authorized.side_effect = RuntimeError("Connection timed out")
    mock_get_client.return_value = mock_client

    from jobstack.server.status import check_telegram_authenticated

    with (
        patch("jobstack.server.status.TELEGRAM_API_ID", 12345),
        patch("jobstack.server.status.TELEGRAM_API_HASH", "hash"),
    ):
        ok, msg = await check_telegram_authenticated()
        assert ok is False
        assert "Connection timed out" in msg


@pytest.mark.anyio
async def test_check_hh_authenticated_no_cookies() -> None:
    """Test check_hh_authenticated when no cookies are provided."""
    from jobstack.server.status import check_hh_authenticated

    ok, msg = await check_hh_authenticated([])
    assert ok is False
    assert "No Headhunter cookies" in msg


@pytest.mark.anyio
async def test_check_hh_authenticated_expired_cookies() -> None:
    """Test check_hh_authenticated when auth cookies are missing or expired."""
    from jobstack.server.status import check_hh_authenticated

    cookies = [{"name": "hhuid", "value": "x", "expirationDate": 1}]
    ok, msg = await check_hh_authenticated(cookies)
    assert ok is False
    assert "missing or expired" in msg


@pytest.mark.anyio
@patch("jobstack.server.status._hh_http_check")
async def test_check_hh_authenticated_unreachable(mock_http: MagicMock) -> None:
    """Test check_hh_authenticated when hh.ru is unreachable."""
    from jobstack.server.status import check_hh_authenticated

    mock_http.side_effect = OSError("timeout")
    cookies = [{"name": "hhuid", "value": "x", "expirationDate": 10**10}]
    ok, msg = await check_hh_authenticated(cookies)
    assert ok is False
    assert "unreachable" in msg


@pytest.mark.anyio
@patch("jobstack.server.status._hh_http_check")
async def test_check_hh_authenticated_success(mock_http: MagicMock) -> None:
    """Test check_hh_authenticated with valid, reachable cookies."""
    from jobstack.server.status import check_hh_authenticated

    cookies = [{"name": "hhuid", "value": "x", "expirationDate": 10**10}]
    ok, msg = await check_hh_authenticated(cookies)
    assert ok is True
    assert msg == "Authenticated"


def test_update_schedule() -> None:
    """Test updating schedule updates DB and returns next run."""
    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    client = TestClient(app)
    response = client.post(
        "/admin/schedule/collection", json={"run_at": "09:30", "repeat_hours": 12}
    )
    assert response.status_code == 200
    data = response.json()
    assert data["status"] == "success"
    assert data["run_at"] == "09:30"
    assert data["repeat_hours"] == 12
    assert "next_run_label" in data

    # Verify updated row in DB
    conn = sqlite3.connect(DB_PATH)
    conn.row_factory = sqlite3.Row
    cursor = conn.cursor()
    cursor.execute(
        "SELECT collection_run_at, collection_repeat_hours "
        "FROM global_settings WHERE id = 1;"
    )
    row = cursor.fetchone()
    conn.close()
    assert row is not None
    assert row["collection_run_at"] == "09:30"
    assert row["collection_repeat_hours"] == 12


def test_trigger_run() -> None:
    """Test that POST /admin/run/{kind} creates run row and starts background task."""
    import asyncio

    import aiosqlite

    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    client = TestClient(app)
    response = client.post("/admin/run/collection")
    assert response.status_code == 200
    data = response.json()
    assert data["status"] == "running"
    assert "run_id" in data

    # Personal jobs require an approved me user
    async def seed() -> None:
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "INSERT INTO users (telegram_id, status, is_me) "
                "VALUES (7, 'approved', 1);"
            )
            await db.execute(
                "INSERT INTO user_prefs (telegram_id, custom_prompt) VALUES (7, '');"
            )
            await db.commit()

    asyncio.run(seed())

    # Try pipeline
    response2 = client.post("/admin/run/pipeline")
    assert response2.status_code == 200
    data2 = response2.json()
    assert data2["status"] == "running"
    assert "run_id" in data2


def test_run_status() -> None:
    """Test that GET /admin/run-status/{kind}/{run_id} returns status details."""
    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    # Seed a collection run and a hh_raise run with the SAME id to prove
    # the lookup is scoped to the job's own table (ids collide across tables).
    conn = sqlite3.connect(DB_PATH)
    cursor = conn.cursor()
    cursor.execute(
        "INSERT INTO collection_runs (started_at, status, posts_collected) "
        "VALUES ('2026-07-01T00:00:00Z', 'success', 42);"
    )
    collection_id = cursor.lastrowid
    cursor.execute(
        "INSERT INTO hh_raise_runs (user_id, started_at, status, resumes_raised) "
        "VALUES (1, '2026-07-01T00:00:00Z', 'success', 7);"
    )
    raise_id = cursor.lastrowid
    conn.commit()
    conn.close()
    assert raise_id == collection_id  # identical ids across run tables

    client = TestClient(app)
    response = client.get(f"/admin/run-status/collection/{collection_id}")
    assert response.status_code == 200
    data = response.json()
    assert data["status"] == "success"
    assert "Collected 42 posts" in data["message"]

    # Same numeric id but scoped to hh_raise must NOT report the collection row.
    response = client.get(f"/admin/run-status/hh_raise/{raise_id}")
    assert response.status_code == 200
    data = response.json()
    assert data["status"] == "success"
    assert "Raised 7 times" in data["message"]

    # Query non-existing run
    response2 = client.get("/admin/run-status/collection/99999")
    assert response2.status_code == 404


def test_dashboard_split_shared_and_me() -> None:
    """Dashboard shows shared jobs and personal jobs only when a me user exists."""
    import asyncio

    import aiosqlite

    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    client = TestClient(app)

    # Without me: only shared scheduler, no Me jobs or HH status
    response = client.get("/")
    assert response.status_code == 200
    assert "Telegram Collection" in response.text
    assert "Headhunter Collection" not in response.text
    assert "Digest Pipeline" not in response.text
    assert "Personal jobs" in response.text

    # With me: shared stays one row, Me has HH auth + 4 jobs
    async def seed() -> None:
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "INSERT INTO users (telegram_id, status, is_me) "
                "VALUES (5, 'approved', 1);"
            )
            await db.execute(
                "INSERT INTO user_prefs (telegram_id, custom_prompt) VALUES (5, '');"
            )
            await db.execute(
                "INSERT INTO hh_sessions (telegram_id, cookies_json, updated_at) "
                "VALUES (5, '[]', '2026-07-02T12:00:00Z');"
            )
            await db.commit()

    asyncio.run(seed())

    response = client.get("/")
    assert response.status_code == 200
    assert "Headhunter Auth" in response.text
    assert "Digest Pipeline" in response.text
    assert "Headhunter Collection" in response.text
    assert "Headhunter Resume Raise" in response.text
    assert "Headhunter Activity Refresh" in response.text


def test_personal_trigger_requires_me() -> None:
    """Personal job triggers return 409 when no approved me user exists."""
    from jobstack.server.app import app
    from jobstack.server.jobs import JOBS

    personal_kinds = [job.kind for job in JOBS if job.personal]

    client = TestClient(app)
    for kind in personal_kinds:
        response = client.post(f"/admin/run/{kind}")
        assert response.status_code == 409, kind


def test_personal_runs_capture_user_id() -> None:
    """Personal run rows capture the current me user_id."""
    import asyncio

    import aiosqlite

    from jobstack.server.app import app
    from jobstack.server.jobs import JOBS
    from jobstack.settings import DB_PATH

    personal_jobs = [job for job in JOBS if job.personal]

    async def seed() -> None:
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "INSERT INTO users (telegram_id, status, is_me) "
                "VALUES (6, 'approved', 1);"
            )
            await db.execute(
                "INSERT INTO user_prefs (telegram_id, custom_prompt) VALUES (6, '');"
            )
            await db.commit()

    asyncio.run(seed())

    client = TestClient(app)
    for job in personal_jobs:
        response = client.post(f"/admin/run/{job.kind}")
        assert response.status_code == 200, job.kind
        run_id = response.json()["run_id"]

        async def verify(table: str, rid: int) -> None:
            async with aiosqlite.connect(DB_PATH) as db:
                db.row_factory = aiosqlite.Row
                row = await (
                    await db.execute(
                        f"SELECT user_id FROM {table} WHERE id = ?;", (rid,)
                    )
                ).fetchone()
                assert row is not None
                assert row["user_id"] == 6

        asyncio.run(verify(job.run_table, run_id))


@patch("jobstack.server.app.check_hh_authenticated", new_callable=AsyncMock)
def test_personal_status_loads_user_cookies(mock_hh: AsyncMock) -> None:
    """Personal status loads selected user's cookies and passes them to HH checker."""
    import asyncio

    import aiosqlite

    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    async def seed() -> None:
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "INSERT INTO users (telegram_id, status, is_me) "
                "VALUES (9, 'approved', 1);"
            )
            await db.execute(
                "INSERT INTO hh_sessions (telegram_id, cookies_json, updated_at) "
                'VALUES (9, \'[{"name": "hh_session"}]\', '
                "'2026-07-02T12:00:00Z');"
            )
            await db.commit()

    asyncio.run(seed())
    mock_hh.return_value = (True, "Authenticated")

    client = TestClient(app)
    response = client.get("/api/personal-status")
    assert response.status_code == 200
    data = response.json()
    assert data["hh"]["ok"] is True
    assert data["hh"]["message"] == "Authenticated"

    mock_hh.assert_awaited_once()
    passed_cookies = mock_hh.call_args.args[0]
    assert passed_cookies == [{"name": "hh_session"}]


def test_personal_tab_conditional() -> None:
    """Personal tab appears only when an approved me user exists."""
    import aiosqlite

    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    client = TestClient(app)

    # No me: no Personal tab, /admin/personal 404
    response = client.get("/")
    assert response.status_code == 200
    assert "/admin/personal" not in response.text
    assert client.get("/admin/personal").status_code == 404

    # Seed approved me user
    async def seed() -> None:
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "INSERT INTO users "
                "(telegram_id, telegram_name, full_name, status, is_me) "
                "VALUES (42, 'me_user', 'Me User', 'approved', 1);"
            )
            await db.execute(
                "INSERT INTO user_prefs "
                "(telegram_id, custom_prompt) "
                "VALUES (42, 'criteria');"
            )
            await db.commit()

    import asyncio

    asyncio.run(seed())

    response = client.get("/")
    assert response.status_code == 200
    assert "Personal" in response.text
    # Personal appears after Users in navigation order
    users_idx = response.text.find("Users")
    personal_idx = response.text.find("Personal")
    assert users_idx != -1
    assert personal_idx != -1
    assert users_idx < personal_idx

    response = client.get("/admin/personal")
    assert response.status_code == 200
    assert "Me User" in response.text
    assert "criteria" in response.text


def test_personal_save_and_stale_submit() -> None:
    """POST saves preferences and rejects stale user submissions."""
    import asyncio

    import aiosqlite

    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    async def seed() -> None:
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute(
                "INSERT INTO users "
                "(telegram_id, telegram_name, full_name, status, is_me) "
                "VALUES (10, 'first', 'First', 'approved', 1);"
            )
            await db.execute(
                "INSERT INTO user_prefs (telegram_id, custom_prompt) "
                "VALUES (10, 'old');"
            )
            await db.execute(
                "INSERT INTO users "
                "(telegram_id, telegram_name, full_name, status, is_me) "
                "VALUES (20, 'second', 'Second', 'approved', 0);"
            )
            await db.commit()

    asyncio.run(seed())

    client = TestClient(app)

    response = client.post(
        "/admin/personal",
        data={
            "telegram_id": "10",
            "custom_prompt": "new criteria",
        },
        follow_redirects=False,
    )
    assert response.status_code == 303

    async def verify() -> None:
        async with aiosqlite.connect(DB_PATH) as db:
            db.row_factory = aiosqlite.Row
            row = await (
                await db.execute(
                    "SELECT custom_prompt FROM user_prefs WHERE telegram_id = 10;"
                )
            ).fetchone()
            assert row is not None
            assert row["custom_prompt"] == "new criteria"

    asyncio.run(verify())

    # Switch me to user 20 and submit stale telegram_id 10
    async def switch_me() -> None:
        async with aiosqlite.connect(DB_PATH) as db:
            await db.execute("UPDATE users SET is_me = 0 WHERE telegram_id = 10;")
            await db.execute("UPDATE users SET is_me = 1 WHERE telegram_id = 20;")
            await db.commit()

    asyncio.run(switch_me())

    response = client.post(
        "/admin/personal",
        data={
            "telegram_id": "10",
            "custom_prompt": "stale",
        },
    )
    assert response.status_code == 409

    async def verify_stale() -> None:
        async with aiosqlite.connect(DB_PATH) as db:
            db.row_factory = aiosqlite.Row
            row = await (
                await db.execute(
                    "SELECT custom_prompt FROM user_prefs WHERE telegram_id = 10;"
                )
            ).fetchone()
            assert row is not None
            assert row["custom_prompt"] == "new criteria"

    asyncio.run(verify_stale())


def test_update_schedule_sets_collection_event() -> None:
    """POSTing a collection schedule update sets the collection changed event."""
    from jobstack.server.app import app
    from jobstack.server.jobs import get_job_spec

    event = get_job_spec("collection").schedule_changed
    event.clear()
    client = TestClient(app)
    client.post(
        "/admin/schedule/collection",
        json={"run_at": "01:05", "repeat_hours": 1},
    )
    assert event.is_set()


def test_update_schedule_hh_does_not_set_collection_event() -> None:
    """POSTing an HH schedule update does NOT set the collection changed event."""
    from jobstack.server.app import app
    from jobstack.server.jobs import get_job_spec

    event = get_job_spec("collection").schedule_changed
    event.clear()
    client = TestClient(app)
    client.post(
        "/admin/schedule/hh_collection", json={"run_at": "08:00", "repeat_hours": None}
    )
    assert not event.is_set()


def test_lifespan_starts_and_cancels_scheduler() -> None:
    """Lifespan starts scheduler tasks and cancels them on exit."""
    import asyncio

    started = False
    cancelled = False

    async def fake_scheduler(*args: object, **kwargs: object) -> None:
        nonlocal started, cancelled
        started = True
        try:
            await asyncio.sleep(9999)
        except asyncio.CancelledError:
            cancelled = True
            raise

    async def run() -> None:
        import jobstack.server.app as app_mod

        original = app_mod.run_scheduler
        app_mod.run_scheduler = fake_scheduler
        try:
            async with app_mod.lifespan(app_mod.app):
                await asyncio.sleep(0)  # yield so create_task runs fake_scheduler
        finally:
            app_mod.run_scheduler = original

    asyncio.run(run())
    assert started
    assert cancelled


def test_headhunter_save_queries() -> None:
    """Test GET and POST on global Headhunter settings page."""
    import aiosqlite

    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    client = TestClient(app)

    # GET headhunter page
    response = client.get("/admin/headhunter")
    assert response.status_code == 200
    assert "Headhunter Search Queries" in response.text

    # POST to update headhunter settings
    response = client.post(
        "/admin/headhunter",
        data={
            "hh_search_queries": "  query_a  \n\n query_b ",
        },
        follow_redirects=False,
    )
    assert response.status_code == 303

    async def verify() -> None:
        async with aiosqlite.connect(DB_PATH) as db:
            db.row_factory = aiosqlite.Row
            row = await (
                await db.execute(
                    "SELECT hh_search_queries_json FROM global_settings WHERE id = 1;"
                )
            ).fetchone()
            assert row is not None
            assert row["hh_search_queries_json"] == '["query_a", "query_b"]'

    import asyncio

    asyncio.run(verify())


@pytest.fixture
def anyio_backend() -> str:
    """Force anyio to use asyncio backend (aiosqlite requires it)."""
    return "asyncio"


# ---------------------------------------------------------------------------
# Bounded shutdown helpers
# ---------------------------------------------------------------------------


async def _stubborn() -> None:
    """Swallow cancellation and await a future that never completes."""
    try:
        await asyncio.sleep(3600)
    except asyncio.CancelledError:
        await asyncio.Event().wait()
        raise


@pytest.mark.anyio
async def test_cancel_tasks_empty() -> None:
    """An empty task list is a no-op."""
    from jobstack.server.app import _cancel_tasks

    await _cancel_tasks([])


@pytest.mark.anyio
async def test_cancel_tasks_stops_prompt_tasks() -> None:
    """A sleeping task is cancelled promptly and reported done."""
    from jobstack.server.app import _cancel_tasks

    task = asyncio.create_task(asyncio.sleep(60))
    await _cancel_tasks([task])
    assert task.done()
    assert task.cancelled()


@pytest.mark.anyio
async def test_cancel_tasks_abandons_stubborn_task() -> None:
    """A task that swallows cancellation is abandoned after the deadline."""
    from jobstack.server.app import _cancel_tasks

    task = asyncio.create_task(_stubborn())
    await asyncio.sleep(0.01)
    started = time.monotonic()
    await _cancel_tasks([task], timeout=0.05)
    elapsed = time.monotonic() - started
    assert elapsed < 2.0
    assert not task.done()
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task


@pytest.mark.anyio
async def test_shutdown_shared_client_none() -> None:
    """No shared client installed -> nothing to disconnect."""
    from jobstack.server.app import _shutdown_shared_telegram_client
    from jobstack.telegram.client import set_shared_client

    set_shared_client(None)
    await _shutdown_shared_telegram_client()


@pytest.mark.anyio
async def test_shutdown_shared_client_disconnects() -> None:
    """The shared client is disconnected and cleared."""
    from jobstack.server.app import _shutdown_shared_telegram_client
    from jobstack.telegram.client import get_shared_client, set_shared_client

    client = MagicMock()
    client.disconnect = AsyncMock()
    set_shared_client(client)
    await _shutdown_shared_telegram_client()
    client.disconnect.assert_awaited_once()
    assert get_shared_client() is None


@pytest.mark.anyio
async def test_shutdown_shared_client_bounded() -> None:
    """A client whose disconnect hangs is bounded by the timeout."""
    from jobstack.server.app import _shutdown_shared_telegram_client
    from jobstack.telegram.client import set_shared_client

    async def never() -> None:
        await asyncio.Event().wait()

    client = MagicMock()
    client.disconnect = AsyncMock(side_effect=never)
    set_shared_client(client)
    started = time.monotonic()
    await _shutdown_shared_telegram_client(timeout=0.05)
    elapsed = time.monotonic() - started
    assert elapsed < 2.0


# ---------------------------------------------------------------------------
# Bounded startup connect
# ---------------------------------------------------------------------------


def _fake_telethon(*, connect: AsyncMock, authorized: AsyncMock) -> MagicMock:
    """Build a fake ``telethon`` module exposing a controllable TelegramClient."""
    module = MagicMock()
    module.TelegramClient = MagicMock(return_value=MagicMock())
    module.TelegramClient.return_value.connect = connect
    module.TelegramClient.return_value.is_user_authorized = authorized
    module.TelegramClient.return_value.disconnect = AsyncMock()
    return module


@pytest.mark.anyio
async def test_connect_shared_client_skipped_without_credentials() -> None:
    """No API credentials configured -> returns None without importing telethon."""
    from jobstack.server.app import _connect_shared_telegram_client

    with (
        patch("jobstack.server.app.TELEGRAM_API_ID", ""),
        patch("jobstack.server.app.TELEGRAM_API_HASH", ""),
    ):
        assert await _connect_shared_telegram_client() is None


@pytest.mark.anyio
async def test_connect_shared_client_hanging_connect_is_bounded() -> None:
    """A connect that never resolves is abandoned after the timeout."""
    import sys

    from jobstack.server.app import _connect_shared_telegram_client
    from jobstack.telegram.client import set_shared_client

    async def never() -> None:
        await asyncio.Event().wait()

    fake = _fake_telethon(connect=AsyncMock(side_effect=never), authorized=AsyncMock())
    set_shared_client(None)
    with (
        patch("jobstack.server.app.TELEGRAM_API_ID", 123),
        patch("jobstack.server.app.TELEGRAM_API_HASH", "hash"),
        patch.dict(sys.modules, {"telethon": fake}),
    ):
        started = time.monotonic()
        result = await _connect_shared_telegram_client(timeout=0.05)
        elapsed = time.monotonic() - started
    assert elapsed < 2.0
    assert result is None


@pytest.mark.anyio
async def test_connect_shared_client_returns_client_when_authorized() -> None:
    """An authorized client is returned and left connected."""
    import sys

    from jobstack.server.app import _connect_shared_telegram_client
    from jobstack.telegram.client import set_shared_client

    fake = _fake_telethon(connect=AsyncMock(), authorized=AsyncMock(return_value=True))
    set_shared_client(None)
    with (
        patch("jobstack.server.app.TELEGRAM_API_ID", 123),
        patch("jobstack.server.app.TELEGRAM_API_HASH", "hash"),
        patch.dict(sys.modules, {"telethon": fake}),
    ):
        result = await _connect_shared_telegram_client(timeout=0.05)
    assert result is not None
    client = fake.TelegramClient.return_value
    assert result is client
    client.connect.assert_awaited_once()
    client.is_user_authorized.assert_awaited_once()


# ---------------------------------------------------------------------------
# Bot polling owns signals (uvicorn must keep SIGTERM/SIGINT)
# ---------------------------------------------------------------------------


@pytest.mark.anyio
async def test_start_bot_task_disables_aiogram_signal_handling(
    tmp_path: object,
) -> None:
    """Polling must not shadow uvicorn's SIGTERM/SIGINT handlers."""
    from pathlib import Path

    from jobstack.server.bot import start_bot_task

    fake_bot = MagicMock()
    fake_dp = MagicMock()
    fake_dp.message.middleware = MagicMock()
    fake_dp.include_router = MagicMock()
    fake_dp.start_polling = AsyncMock()

    async def fake_start(*args: object, **kwargs: object) -> None:
        await asyncio.sleep(3600)

    fake_dp.start_polling.side_effect = fake_start

    app = MagicMock()
    app.state = MagicMock()

    with (
        patch("jobstack.server.bot.TELEGRAM_BOT_TOKEN", "token"),
        patch("aiogram.Bot", return_value=fake_bot),
        patch("aiogram.Dispatcher", return_value=fake_dp),
    ):
        task = await start_bot_task(app, Path("/tmp/jobstack.db"))

    assert task is not None
    await asyncio.sleep(0.01)
    fake_dp.start_polling.assert_awaited_once()
    call_kwargs = fake_dp.start_polling.await_args[1]
    assert call_kwargs.get("handle_signals") is False
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
