"""Unit tests for Telegram Bot handlers, middleware, and user admin."""

from __future__ import annotations

import importlib
import logging
from datetime import datetime, timedelta, timezone
from unittest.mock import AsyncMock, MagicMock, patch

import aiosqlite
import pytest
from fastapi.testclient import TestClient


@pytest.fixture
def anyio_backend() -> str:
    """Force anyio to use asyncio backend for these tests."""
    return "asyncio"


@pytest.mark.anyio
async def test_get_me_user_and_cookies() -> None:
    """Test db helpers for getting active 'me' user and their cookies."""
    from jobstack.server.personal import get_hh_cookies, get_me_user
    from jobstack.settings import DB_PATH

    with pytest.raises(ValueError, match="Expected one approved me user"):
        await get_me_user(DB_PATH)

    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            "INSERT INTO users (telegram_id, telegram_name, full_name, status, is_me) "
            "VALUES (123, 'testuser', 'Test User', 'approved', 1);"
        )
        await db.execute(
            "INSERT INTO user_prefs (telegram_id, custom_prompt) "
            "VALUES (123, 'custom append');"
        )
        await db.execute(
            "INSERT INTO hh_sessions (telegram_id, cookies_json, updated_at) "
            "VALUES (123, "
            '\'[{"name": "test_cookie", "value": "123"}]\', '
            "'2026-07-02T12:00:00Z');"
        )
        await db.commit()

    user = await get_me_user(DB_PATH)
    assert user.telegram_id == 123
    assert user.custom_prompt == "custom append"

    cookies = await get_hh_cookies(123, DB_PATH)
    assert len(cookies) == 1
    assert cookies[0]["name"] == "test_cookie"


@pytest.mark.anyio
async def test_personal_user_snapshot() -> None:
    """Test selected-user snapshot helpers."""
    from jobstack.server.personal import (
        PersonalUser,
        get_hh_cookies,
        get_me_user,
        get_optional_me_user,
    )
    from jobstack.settings import DB_PATH

    with pytest.raises(ValueError, match="Expected one approved me user"):
        await get_me_user(DB_PATH)
    assert await get_optional_me_user(DB_PATH) is None

    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            "INSERT INTO users (telegram_id, telegram_name, full_name, status, is_me) "
            "VALUES (111, 'first', 'First User', 'approved', 1);"
        )
        await db.execute(
            "INSERT INTO user_prefs "
            "(telegram_id, custom_prompt) "
            "VALUES (111, 'role criteria');"
        )
        await db.execute(
            "INSERT INTO hh_sessions (telegram_id, cookies_json, updated_at) "
            'VALUES (111, \'[{"name": "hh_session", "value": "abc"}]\', '
            "'2026-07-02T12:00:00Z');"
        )
        await db.commit()

    user = await get_me_user(DB_PATH)
    assert user == PersonalUser(
        telegram_id=111,
        telegram_name="first",
        full_name="First User",
        custom_prompt="role criteria",
    )
    assert await get_optional_me_user(DB_PATH) == user

    cookies = await get_hh_cookies(111, DB_PATH)
    assert cookies == [{"name": "hh_session", "value": "abc"}]

    with pytest.raises(ValueError, match="No Headhunter cookies set"):
        await get_hh_cookies(999, DB_PATH)

    # Switch me
    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            "INSERT INTO users (telegram_id, telegram_name, full_name, status, is_me) "
            "VALUES (222, 'second', 'Second User', 'approved', 0);"
        )
        await db.execute(
            "INSERT INTO user_prefs "
            "(telegram_id, custom_prompt) "
            "VALUES (222, 'other criteria');"
        )
        await db.execute("UPDATE users SET is_me = 0 WHERE telegram_id = 111;")
        await db.execute("UPDATE users SET is_me = 1 WHERE telegram_id = 222;")
        await db.commit()

    switched = await get_me_user(DB_PATH)
    assert switched.telegram_id == 222
    assert switched.custom_prompt == "other criteria"


@pytest.mark.anyio
async def test_bot_auth_middleware() -> None:
    """Test AuthMiddleware registers pending and blocks non-approved users."""
    from aiogram.types import Message

    from jobstack.bot.auth import AuthMiddleware
    from jobstack.settings import DB_PATH

    middleware = AuthMiddleware()
    handler = AsyncMock(return_value="handler_called")

    # Mock Message and User
    user = MagicMock()
    user.id = 999
    user.username = "testpending"
    user.first_name = "Pending"
    user.last_name = "User"

    event = AsyncMock(spec=Message)
    event.from_user = user
    event.answer = AsyncMock()

    bot_mock = MagicMock()
    bot_mock.db_path = DB_PATH
    data: dict = {"bot": bot_mock}

    # 1. New user registration
    res = await middleware(handler, event, data)
    assert res is None
    event.answer.assert_called_with(
        "Your request is pending operator approval. (Telegram ID: 999)"
    )
    handler.assert_not_called()

    # 2. Blocked user check
    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute("UPDATE users SET status = 'blocked' WHERE telegram_id = 999;")
        await db.commit()

    event.answer.reset_mock()
    res = await middleware(handler, event, data)
    assert res is None
    event.answer.assert_not_called()


@pytest.mark.anyio
async def test_server_user_endpoints() -> None:
    """Test user administration router endpoints."""
    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    client = TestClient(app)

    # 1. GET /admin/users (initially empty list)
    resp = client.get("/admin/users")
    assert resp.status_code == 200
    assert "No users registered yet" in resp.text

    # Seed pending user
    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            "INSERT INTO users (telegram_id, telegram_name, full_name, status, is_me) "
            "VALUES (555, 'pending_user', 'Pending Person', 'pending', 0);"
        )
        await db.commit()

    # Verify user appears on page
    resp = client.get("/admin/users")
    assert resp.status_code == 200
    assert "Pending Person" in resp.text

    # 2. Approve user
    resp = client.post(
        "/admin/users/555/status",
        data={"status": "approved"},
        follow_redirects=True,
    )
    assert resp.status_code == 200
    assert "approved" in resp.text

    # 3. Set user as me
    resp = client.post("/admin/users/555/set-me", follow_redirects=True)
    assert resp.status_code == 200
    assert "👉 Current Me" in resp.text

    # 4. Demote user by setting status to blocked (should clear is_me)
    resp = client.post(
        "/admin/users/555/status",
        data={"status": "blocked"},
        follow_redirects=True,
    )
    assert resp.status_code == 200
    assert "👉 Current Me" not in resp.text

    # 5. Delete user
    resp = client.post("/admin/users/555/delete", follow_redirects=True)
    assert resp.status_code == 200
    assert "No users registered yet" in resp.text


@pytest.mark.anyio
async def test_bot_setup_handlers() -> None:
    """Test /custom_prompt and /hh_auth command handlers."""
    from jobstack.bot.setup import (
        cmd_custom_prompt,
        cmd_help,
        cmd_hh_auth,
        cmd_start,
        process_cookies,
        process_custom_prompt,
    )
    from jobstack.settings import DB_PATH

    message = AsyncMock()
    message.from_user.id = 777
    message.answer = AsyncMock()
    message.bot = MagicMock()
    message.bot.db_path = DB_PATH
    state = AsyncMock()

    # /start /help
    await cmd_start(message)
    message.answer.assert_called()

    await cmd_help(message)
    message.answer.assert_called()

    # /custom_prompt (get)
    await cmd_custom_prompt(message, state)
    state.set_state.assert_called()

    # Process custom prompt cancel
    message.text = "/cancel"
    await process_custom_prompt(message, state)
    state.clear.assert_called()

    # Process custom prompt success
    message.text = "My new prompt append"
    await process_custom_prompt(message, state)
    message.answer.assert_called_with("✅ Custom prompt updated successfully!")

    # Verify in DB
    async with aiosqlite.connect(DB_PATH) as db:
        async with db.execute(
            "SELECT custom_prompt FROM user_prefs WHERE telegram_id = 777;"
        ) as cursor:
            row = await cursor.fetchone()
            assert row is not None
            assert row[0] == "My new prompt append"

    # /hh_auth status check
    await cmd_hh_auth(message, state)
    state.set_state.assert_called()

    # Process cookies cancel
    message.text = "/cancel"
    await process_cookies(message, state)
    state.clear.assert_called()

    # Process cookies validation failure (json parsing)
    message.text = "invalid json"
    await process_cookies(message, state)
    message.answer.assert_any_call(
        "❌ Invalid JSON format: Expecting value: line 1 column 1 (char 0). "
        "Please try again or send /cancel."
    )

    # Process cookies validation failure (auth check fails)
    message.text = '[{"name": "test", "value": "123"}]'
    with patch("jobstack.bot.setup.check_hh_auth", return_value=(False, "Expired")):
        await process_cookies(message, state)
        message.answer.assert_any_call(
            "❌ Validation failed: Expired. Please check your cookies and try again."
        )

    # Process cookies validation success
    with patch(
        "jobstack.bot.setup.check_hh_auth", return_value=(True, "Authenticated")
    ):
        await process_cookies(message, state)
        message.answer.assert_any_call("✅ Headhunter authenticated successfully!")


@pytest.mark.anyio
async def test_digest_delivery_compilation() -> None:
    """Deliver exactly one validated digest and return its persisted text."""
    from aiogram import Bot

    from jobstack.bot.delivery import send_digest

    # Test delivery trigger
    mock_bot = AsyncMock(spec=Bot)
    ads = [
        {
            "fingerprint": "fp1",
            "title": "Job A",
            "employer": "Acme",
            "url": "http://link",
            "body": "text",
            "work_mode": "remote",
        }
    ]
    classifications = [{"fingerprint": "fp1", "fit": "strong", "reasons": ["great"]}]

    digest = await send_digest(mock_bot, 123, ads, classifications)
    mock_bot.send_message.assert_called_once()
    assert "Job A" in digest
    assert mock_bot.send_message.call_args.kwargs["text"] == digest


@pytest.mark.anyio
async def test_digest_delivery_does_not_fallback_after_validation_error() -> None:
    """Invalid output fails visibly rather than dumping source ads."""
    from jobstack.bot.delivery import send_digest
    from jobstack.digest.validate import DigestValidationError

    mock_bot = AsyncMock()
    with patch(
        "jobstack.bot.delivery.assemble_digest",
        return_value=("<strong>bad</strong>", []),
    ):
        with pytest.raises(DigestValidationError):
            await send_digest(mock_bot, 123, [], [])
    mock_bot.send_message.assert_not_called()


@pytest.mark.anyio
async def test_background_runners(caplog: pytest.LogCaptureFixture) -> None:
    """Test the modified background runner functions executing for 'me' user."""
    from jobstack.server.runners import (
        run_collection_in_background,
        run_hh_collection_in_background,
        run_hh_raise_in_background,
        run_hh_refresh_in_background,
        run_pipeline_in_background,
    )
    from jobstack.settings import DB_PATH

    caplog.set_level(logging.INFO)

    # Seed 'me' user and cookies
    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            "INSERT INTO collection_runs (id, started_at, status) "
            "VALUES (1, '2026', 'running');"
        )
        await db.execute(
            "INSERT INTO users (telegram_id, telegram_name, full_name, status, is_me) "
            "VALUES (888, 'me_user', 'Me User', 'approved', 1);"
        )
        await db.execute(
            "INSERT INTO user_prefs "
            "(telegram_id, custom_prompt) "
            "VALUES (888, 'criteria');"
        )
        await db.execute(
            "UPDATE global_settings SET hh_search_queries_json = ? WHERE id = 1;",
            ('["pm", "po"]',),
        )
        await db.execute(
            "INSERT INTO hh_sessions (telegram_id, cookies_json, updated_at) "
            "VALUES (888, "
            '\'[{"name": "c", "value": "v"}]\', '
            "'2026-07-02T12:00:00Z');"
        )
        await db.execute(
            "INSERT INTO ads (fingerprint, source, title, published_at, "
            "added_at, updated_at, body, work_mode, contacts) "
            "VALUES ('fp1', 'tg', 'Title', '2026', '2026', '2026', "
            "'Body', 'remote', '[]');"
        )
        # Seed runs tables
        await db.execute(
            "INSERT INTO pipeline_runs (id, user_id, started_at, status) "
            "VALUES (1, 888, '2026', 'running');"
        )
        await db.execute(
            "INSERT INTO hh_collection_runs (id, user_id, started_at, status) "
            "VALUES (1, 888, '2026', 'running');"
        )
        await db.execute(
            "INSERT INTO hh_raise_runs (id, user_id, started_at, status) "
            "VALUES (1, 888, '2026', 'running');"
        )
        await db.execute(
            "INSERT INTO hh_refresh_runs (id, user_id, started_at, status) "
            "VALUES (1, 888, '2026', 'running');"
        )
        await db.commit()

    # 1. Real collection uses incremental fetch and AI normalization.
    raw_post = {
        "channel_id": 1,
        "message_id": 1,
        "folder": "HR",
        "published_at": "2026-07-02T12:00:00Z",
        "text": "Ищем Product Manager в Acme",
        "url": "https://t.me/jobs/1",
    }
    normalized = {
        "fingerprint": "normalized-fp",
        "source_fingerprint": "raw-fp",
        "source": "telegram",
        "title": "Product Manager",
        "employer": "Acme",
        "body": raw_post["text"],
        "published_at": raw_post["published_at"],
        "work_mode": "remote",
        "url": raw_post["url"],
    }
    from jobstack.telegram.fetch import FetchResult

    started = datetime.now(timezone.utc)
    with (
        patch(
            "jobstack.telegram.fetch.fetch_jobs",
            return_value=FetchResult([raw_post], {1: 1}, 1, []),
        ) as fetch,
        patch(
            "jobstack.telegram.filter.filter_raw_telegram_posts",
            return_value=[normalized],
        ) as normalize,
    ):
        await run_collection_in_background(1, DB_PATH)
    ended = datetime.now(timezone.utc)
    assert "limit_channels" not in fetch.call_args.kwargs
    assert "limit_per_channel" not in fetch.call_args.kwargs
    assert fetch.call_args.kwargs["checkpoints"] == {}
    cutoff = fetch.call_args.kwargs["bootstrap_since"]
    assert started - timedelta(hours=24) <= cutoff <= ended - timedelta(hours=24)
    normalize.assert_awaited_once()
    assert normalize.call_args.kwargs["budget"].context_tokens == 512_000
    assert normalize.call_args.kwargs["budget"].safety_ratio == 0.85
    assert "Telegram collection summary" in caplog.text
    async with aiosqlite.connect(DB_PATH) as db:
        checkpoint = await (
            await db.execute(
                "SELECT last_message_id FROM telegram_channel_checkpoints "
                "WHERE channel_id = 1;"
            )
        ).fetchone()
        collection = await (
            await db.execute(
                "SELECT status, posts_collected FROM collection_runs WHERE id = 1;"
            )
        ).fetchone()
    assert checkpoint == (1,)
    assert collection == ("success", 1)

    # 2. Pipeline failure is visible and sends no fallback digest.
    with (
        patch(
            "jobstack.digest.pipeline.filter_and_classify_ads",
            side_effect=Exception("LLM error"),
        ),
        patch(
            "jobstack.server.bot.get_bot",
            return_value=AsyncMock(),
        ) as mock_bot,
    ):
        await run_pipeline_in_background(1, DB_PATH)

    async with aiosqlite.connect(DB_PATH) as db:
        db.row_factory = aiosqlite.Row
        async with db.execute(
            "SELECT status, error_message FROM pipeline_runs WHERE id = 1;"
        ) as cursor:
            row = await cursor.fetchone()
            assert row is not None
            assert row["status"] == "failed"
            assert "LLM error" in row["error_message"]
    mock_bot.return_value.send_message.assert_not_called()

    # 3. HH collection run propagates stored queries
    with patch(
        "jobstack.headhunter.fetch.fetch_vacancies", return_value=[]
    ) as fetch_hh:
        await run_hh_collection_in_background(1, DB_PATH)
    passed_queries = (
        fetch_hh.call_args.kwargs.get("search_queries") or fetch_hh.call_args.args[1]
    )
    assert passed_queries == ["pm", "po"]

    # 4. HH raise run
    raise_mod = importlib.import_module("jobstack.headhunter.raise")
    RaiseResult = raise_mod.RaiseResult

    with patch(
        "jobstack.headhunter.raise.raise_resumes",
        return_value=RaiseResult(discovered=1, actionable=0, raised=1),
    ) as raise_resumes:
        await run_hh_raise_in_background(1, DB_PATH)
    assert raise_resumes.await_count == 1

    async with aiosqlite.connect(DB_PATH) as db:
        row = await (
            await db.execute(
                "SELECT status, resumes_raised FROM hh_raise_runs WHERE id = 1;"
            )
        ).fetchone()
    assert row == ("success", 1)

    # 5. HH refresh run propagates stored queries
    with patch(
        "jobstack.headhunter.refresh.run_activity", return_value=3
    ) as refresh_activity:
        await run_hh_refresh_in_background(1, DB_PATH)
    assert refresh_activity.call_args.kwargs["search_queries"] == ["pm", "po"]


@pytest.mark.anyio
async def test_hh_raise_bails_out_on_zero_progress() -> None:
    """A raise pass that finds actionable buttons but raises none must abort."""
    import importlib

    from jobstack.server.runners import run_hh_raise_in_background
    from jobstack.settings import DB_PATH

    raise_mod = importlib.import_module("jobstack.headhunter.raise")
    RaiseResult = raise_mod.RaiseResult

    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            "INSERT INTO users (telegram_id, status, is_me) "
            "VALUES (999, 'approved', 1);"
        )
        await db.execute(
            "INSERT INTO hh_sessions (telegram_id, cookies_json, updated_at) "
            'VALUES (999, \'[{"name": "c", "value": "v"}]\', '
            "'2026-07-02T12:00:00Z');"
        )
        await db.execute(
            "INSERT INTO hh_raise_runs (id, user_id, started_at, status) "
            "VALUES (2, 999, '2026', 'running');"
        )
        await db.commit()

    # One pass returns actionable=1 but raised=0 (stale session / unclickable
    # button). The runner must NOT loop forever; it aborts and fails the run.
    with patch(
        "jobstack.headhunter.raise.raise_resumes",
        return_value=RaiseResult(discovered=1, actionable=1, raised=0),
    ) as raise_resumes:
        await run_hh_raise_in_background(2, DB_PATH)

    assert raise_resumes.await_count == 1
    async with aiosqlite.connect(DB_PATH) as db:
        row = await (
            await db.execute(
                "SELECT status, error_message, resumes_raised "
                "FROM hh_raise_runs WHERE id = 2;"
            )
        ).fetchone()
    assert row is not None
    assert row[0] == "failed"
    assert "no progress" in row[1].lower()
    assert row[2] == 0


@pytest.mark.anyio
async def test_run_identity_is_durable() -> None:
    """Changing me after trigger does not redirect an in-flight run."""
    from jobstack.server.runners import run_hh_collection_in_background
    from jobstack.settings import DB_PATH

    # Seed two approved users with different cookies and queries
    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            "INSERT INTO users (telegram_id, status, is_me) VALUES (10, 'approved', 1);"
        )
        await db.execute(
            "INSERT INTO user_prefs (telegram_id, custom_prompt) VALUES (10, 'ten');"
        )
        await db.execute(
            "INSERT INTO hh_sessions (telegram_id, cookies_json, updated_at) "
            "VALUES (10, '[{\"name\": \"ten-cookie\"}]', '2026-07-02T12:00:00Z');"
        )
        await db.execute(
            "INSERT INTO users (telegram_id, status, is_me) VALUES (20, 'approved', 0);"
        )
        await db.execute(
            "INSERT INTO user_prefs (telegram_id, custom_prompt) VALUES (20, 'twenty');"
        )
        await db.execute(
            "INSERT INTO hh_sessions (telegram_id, cookies_json, updated_at) "
            "VALUES (20, '[{\"name\": \"twenty-cookie\"}]', '2026-07-02T12:00:00Z');"
        )
        await db.execute(
            "INSERT INTO hh_collection_runs (id, user_id, started_at, status) "
            "VALUES (1, 10, '2026', 'running');"
        )
        await db.execute(
            "UPDATE global_settings SET hh_search_queries_json = ? WHERE id = 1;",
            ('["ten-query"]',),
        )
        await db.commit()

    # Switch me to user 20 before the runner starts
    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute("UPDATE users SET is_me = 0 WHERE telegram_id = 10;")
        await db.execute("UPDATE users SET is_me = 1 WHERE telegram_id = 20;")
        await db.commit()

    with patch("jobstack.headhunter.fetch.fetch_vacancies", return_value=[]) as fetch:
        await run_hh_collection_in_background(1, DB_PATH)

    # Runner must use user 10's queries and cookies, not the new me (20)
    passed_queries = (
        fetch.call_args.kwargs.get("search_queries") or fetch.call_args.args[1]
    )
    assert passed_queries == ["ten-query"]
    assert fetch.call_args.kwargs["cookies"] == [{"name": "ten-cookie"}]


@pytest.mark.anyio
async def test_collection_runner_preserves_progress_on_channel_failure() -> None:
    """Persist successful channels but fail the run when another channel fails."""
    from jobstack.server.runners import run_collection_in_background
    from jobstack.settings import DB_PATH
    from jobstack.telegram.fetch import FetchResult

    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            "INSERT INTO collection_runs (id, started_at, status) "
            "VALUES (1, '2026-07-02T12:00:00+00:00', 'running');"
        )
        await db.commit()

    raw_post = {
        "channel_id": 10,
        "message_id": 9,
        "folder": "HR",
        "published_at": "2026-07-02T12:00:00+00:00",
        "text": "Product Manager",
        "url": "https://t.me/jobs/9",
    }
    normalized = {
        "fingerprint": "normalized-fp",
        "source_fingerprint": "raw-fp",
        "source": "telegram",
        "title": "Product Manager",
        "body": raw_post["text"],
        "published_at": raw_post["published_at"],
        "work_mode": "unclear",
        "url": raw_post["url"],
    }
    with (
        patch(
            "jobstack.telegram.fetch.fetch_jobs",
            return_value=FetchResult([raw_post], {10: 9}, 2, [20]),
        ),
        patch(
            "jobstack.telegram.filter.filter_raw_telegram_posts",
            return_value=[normalized],
        ),
        patch("jobstack.storage.ads.prune_retained_data") as prune,
    ):
        await run_collection_in_background(1, DB_PATH)

    prune.assert_not_called()
    async with aiosqlite.connect(DB_PATH) as db:
        checkpoint = await (
            await db.execute(
                "SELECT last_message_id FROM telegram_channel_checkpoints "
                "WHERE channel_id = 10;"
            )
        ).fetchone()
        run = await (
            await db.execute(
                "SELECT status, error_message FROM collection_runs WHERE id = 1;"
            )
        ).fetchone()
        raw_count = await (
            await db.execute("SELECT COUNT(*) FROM raw_telegram_posts;")
        ).fetchone()
        ad_count = await (await db.execute("SELECT COUNT(*) FROM ads;")).fetchone()
    assert checkpoint == (9,)
    assert run is not None and run[0] == "failed" and "20" in run[1]
    assert raw_count == (1,)
    assert ad_count == (1,)


@pytest.mark.anyio
async def test_pipeline_uses_current_window_and_persists_one_digest(
    caplog: pytest.LogCaptureFixture,
) -> None:
    """Successful compilation excludes ads already covered by a prior run."""
    from jobstack.server.runners import run_pipeline_in_background
    from jobstack.settings import DB_PATH

    caplog.set_level(logging.INFO)

    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            "INSERT INTO users (telegram_id, status, is_me) VALUES (888, 'approved', 1)"
        )
        await db.execute(
            "INSERT INTO pipeline_runs "
            "(id, user_id, started_at, completed_at, status) "
            "VALUES (1, 888, '2026-07-02T09:00:00Z', "
            "'2026-07-02T09:01:00Z', 'success')"
        )
        await db.execute(
            "INSERT INTO pipeline_runs (id, user_id, started_at, status) "
            "VALUES (2, 888, '2026-07-02T10:00:00Z', 'running')"
        )
        for fp, added_at in (
            ("old", "2026-07-02T08:00:00Z"),
            ("new", "2026-07-02T09:30:00Z"),
        ):
            await db.execute(
                "INSERT INTO ads (fingerprint, source, title, published_at, "
                "added_at, updated_at, body, employer, work_mode, contacts, url) "
                "VALUES (?, 'telegram', 'Product Manager', ?, ?, ?, 'Body', "
                "'Acme', 'remote', '[]', 'https://t.me/jobs/1')",
                (fp, added_at, added_at, added_at),
            )
        await db.commit()

    classifications = [
        {
            "fingerprint": "new",
            "fit": "strong",
            "score": 95,
            "reasons": ["Подходит"],
        }
    ]
    mock_bot = AsyncMock()
    with (
        patch(
            "jobstack.digest.pipeline.filter_and_classify_ads",
            return_value=classifications,
        ) as classify,
        patch("jobstack.server.bot.get_bot", return_value=mock_bot),
    ):
        await run_pipeline_in_background(2, DB_PATH)

    classified_ads = classify.call_args.args[0]
    assert [ad["fingerprint"] for ad in classified_ads] == ["new"]
    assert classify.call_args.kwargs["budget"].context_tokens == 512_000
    mock_bot.send_message.assert_awaited_once()
    async with aiosqlite.connect(DB_PATH) as db:
        row = await (await db.execute("SELECT digest_text FROM digests")).fetchone()
        assert row is not None
        assert "Product Manager" in row[0]
        status = await (
            await db.execute("SELECT status FROM pipeline_runs WHERE id=2")
        ).fetchone()
        assert status is not None and status[0] == "success"
    assert "Digest pipeline summary" in caplog.text


@pytest.mark.anyio
async def test_collection_overlap_guard() -> None:
    """run_collection_in_background marks the row skipped when the lock is held."""
    from jobstack.server.runners import COLLECTION_LOCK, run_collection_in_background
    from jobstack.settings import DB_PATH

    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            "INSERT INTO collection_runs (id, started_at, status) "
            "VALUES (1, '2026', 'running');"
        )
        await db.commit()

    with patch("jobstack.telegram.fetch.fetch_jobs") as fetch_mock:
        async with COLLECTION_LOCK:
            await run_collection_in_background(1, DB_PATH)

    fetch_mock.assert_not_called()

    async with aiosqlite.connect(DB_PATH) as db:
        row = await (
            await db.execute(
                "SELECT status, completed_at, error_message "
                "FROM collection_runs WHERE id = 1;"
            )
        ).fetchone()
    assert row is not None
    assert row[0] == "skipped"
    assert row[1] is not None
    assert row[2] == "Collection already running"
