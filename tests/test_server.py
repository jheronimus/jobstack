"""Unit tests for the FastAPI admin server application."""

from __future__ import annotations

import os
import sqlite3
from pathlib import Path
from typing import Generator
from unittest.mock import AsyncMock, patch

import pytest
from fastapi.testclient import TestClient


@pytest.fixture(autouse=True)
def test_db_setup(tmp_path: Path) -> Generator[None, None, None]:
    """Configure temporary SQLite database path and run migrations."""
    db_file = tmp_path / "test_webui.db"
    orig_env = os.environ.get("DB_PATH")
    os.environ["DB_PATH"] = str(db_file)

    # Initialize schema
    from jobstack.storage.db import get_connection, run_migrations

    conn = get_connection(db_file)
    run_migrations(conn)
    conn.close()

    yield

    if orig_env is not None:
        os.environ["DB_PATH"] = orig_env
    else:
        os.environ.pop("DB_PATH", None)


def test_index_page() -> None:
    """Test that index page renders successfully and contains seeded config."""
    from jobstack.server.app import app

    client = TestClient(app)
    response = client.get("/")
    assert response.status_code == 200
    assert "Jobstack Admin" in response.text
    assert "gpt-4o-mini" in response.text


def test_save_settings() -> None:
    """Test that POST to /settings updates values in the database."""
    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    client = TestClient(app)
    payload = {
        "openai_endpoint": "https://api.test.ai/v1",
        "openai_api_key": "testkey-123",
        "openai_model": "test-model-large",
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
    assert row["openai_endpoint"] == "https://api.test.ai/v1"
    assert row["openai_api_key"] == "testkey-123"
    assert row["openai_model"] == "test-model-large"
    assert row["filter_prompt"] == "Filter test prompt"
    assert row["classify_prompt"] == "Classify test prompt"


@patch("jobstack.server.app.check_ai_accessible", new_callable=AsyncMock)
@patch("jobstack.server.app.check_telegram_authenticated", new_callable=AsyncMock)
@patch("jobstack.server.app.check_hh_authenticated", new_callable=AsyncMock)
def test_api_status(mock_hh: AsyncMock, mock_tg: AsyncMock, mock_ai: AsyncMock) -> None:
    """Test that API status checks run and return expected JSON response."""
    mock_ai.return_value = (True, "Mock AI success")
    mock_tg.return_value = (False, "Mock TG unauthorized")
    mock_hh.return_value = (True, "Mock HH success")

    from jobstack.server.app import app

    client = TestClient(app)
    response = client.get("/api/status")
    assert response.status_code == 200

    data = response.json()
    assert data["ai"]["ok"] is True
    assert data["ai"]["message"] == "Mock AI success"
    assert data["telegram"]["ok"] is False
    assert data["telegram"]["message"] == "Mock TG unauthorized"
    assert data["hh"]["ok"] is True
    assert data["hh"]["message"] == "Mock HH success"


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
@patch("jobstack.server.status.TelegramClient")
async def test_check_telegram_authenticated_success(
    mock_client_cls: AsyncMock,
) -> None:
    """Test check_telegram_authenticated when Telethon returns user is authorized."""
    mock_client = AsyncMock()
    mock_client.is_user_authorized.return_value = True
    mock_client_cls.return_value = mock_client

    from jobstack.server.status import check_telegram_authenticated

    with (
        patch("jobstack.server.status.TELEGRAM_API_ID", 12345),
        patch("jobstack.server.status.TELEGRAM_API_HASH", "hash"),
    ):
        ok, msg = await check_telegram_authenticated()
        assert ok is True
        assert msg == "Authenticated"
        mock_client.connect.assert_called_once()
        mock_client.disconnect.assert_called_once()


@pytest.mark.anyio
@patch("jobstack.server.status.TelegramClient")
async def test_check_telegram_authenticated_unauthorized(
    mock_client_cls: AsyncMock,
) -> None:
    """Test check_telegram_authenticated when user is unauthorized."""
    mock_client = AsyncMock()
    mock_client.is_user_authorized.return_value = False
    mock_client_cls.return_value = mock_client

    from jobstack.server.status import check_telegram_authenticated

    with (
        patch("jobstack.server.status.TELEGRAM_API_ID", 12345),
        patch("jobstack.server.status.TELEGRAM_API_HASH", "hash"),
    ):
        ok, msg = await check_telegram_authenticated()
        assert ok is False
        assert "Authorized session not found" in msg
        mock_client.connect.assert_called_once()
        mock_client.disconnect.assert_called_once()


@pytest.mark.anyio
@patch("jobstack.server.status.TelegramClient")
async def test_check_telegram_authenticated_exception(
    mock_client_cls: AsyncMock,
) -> None:
    """Test check_telegram_authenticated handles connection exceptions gracefully."""
    mock_client = AsyncMock()
    mock_client.connect.side_effect = RuntimeError("Connection timed out")
    mock_client_cls.return_value = mock_client

    from jobstack.server.status import check_telegram_authenticated

    with (
        patch("jobstack.server.status.TELEGRAM_API_ID", 12345),
        patch("jobstack.server.status.TELEGRAM_API_HASH", "hash"),
    ):
        ok, msg = await check_telegram_authenticated()
        assert ok is False
        assert "Connection timed out" in msg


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
    from jobstack.server.app import app

    client = TestClient(app)
    response = client.post("/admin/run/collection")
    assert response.status_code == 200
    data = response.json()
    assert data["status"] == "running"
    assert "run_id" in data

    # Try pipeline
    response2 = client.post("/admin/run/pipeline")
    assert response2.status_code == 200
    data2 = response2.json()
    assert data2["status"] == "running"
    assert "run_id" in data2


def test_run_status() -> None:
    """Test that GET /admin/run-status/{run_id} returns status details from DB."""
    from jobstack.server.app import app
    from jobstack.settings import DB_PATH

    # Seed a collection run
    conn = sqlite3.connect(DB_PATH)
    cursor = conn.cursor()
    cursor.execute(
        "INSERT INTO collection_runs (started_at, status, posts_collected) "
        "VALUES ('2026-07-01T00:00:00Z', 'success', 42);"
    )
    run_id = cursor.lastrowid
    conn.commit()
    conn.close()

    client = TestClient(app)
    response = client.get(f"/admin/run-status/{run_id}")
    assert response.status_code == 200
    data = response.json()
    assert data["status"] == "success"
    assert data["run_id"] == run_id
    assert "Collected 42 posts" in data["message"]

    # Query non-existing run
    response2 = client.get("/admin/run-status/99999")
    assert response2.status_code == 404
