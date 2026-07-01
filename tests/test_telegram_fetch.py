"""Tests for the Telegram fetch module."""

from __future__ import annotations

import asyncio
import json
from dataclasses import dataclass
from datetime import datetime
from typing import Any, AsyncGenerator

import pytest
from telethon.errors import FloodWaitError

from jobstack.telegram.fetch import _input_peer_id, fetch_jobs


@dataclass
class FakeEntity:
    id: int
    username: str | None = None


@dataclass
class FakeDialog:
    name: str
    entity: FakeEntity


@dataclass
class FakeMessage:
    id: int
    text: str
    date: datetime


@dataclass
class FakePeerChannel:
    channel_id: int


@dataclass
class FakePeerChat:
    chat_id: int


@dataclass
class FakePeerUser:
    user_id: int


@dataclass
class FakeDialogFilter:
    title: str
    include_peers: list[Any]


@dataclass
class FakeDialogFiltersResult:
    filters: list[FakeDialogFilter]


class MockTelegramClient:
    def __init__(self, session: str, api_id: int, api_hash: str) -> None:
        self.session = session
        self.api_id = api_id
        self.api_hash = api_hash
        self.connected = False
        self.authorized = True
        self.folders = [
            FakeDialogFilter(
                title="HR",
                include_peers=[FakePeerChannel(channel_id=123)],
            )
        ]
        self.dialogs = [
            FakeDialog(
                name="Channel 1",
                entity=FakeEntity(id=123, username="chan1"),
            ),
            FakeDialog(
                name="Channel 2",
                entity=FakeEntity(id=456, username="chan2"),
            ),
        ]
        self.messages = [
            FakeMessage(
                id=1,
                text="Job Post 1",
                date=datetime(2026, 7, 2, 12, 0),
            ),
            FakeMessage(id=2, text="   ", date=datetime(2026, 7, 2, 12, 5)),
            FakeMessage(
                id=3,
                text="Job Post 2",
                date=datetime(2026, 7, 2, 12, 10),
            ),
        ]
        self.raise_flood_wait = False

    async def connect(self) -> None:
        self.connected = True

    async def disconnect(self) -> None:
        self.connected = False

    async def is_user_authorized(self) -> bool:
        return self.authorized

    async def __call__(self, request: Any) -> Any:
        return FakeDialogFiltersResult(filters=self.folders)

    async def iter_dialogs(self) -> AsyncGenerator[FakeDialog, None]:
        for d in self.dialogs:
            yield d

    async def iter_messages(
        self, dialog: Any, limit: int
    ) -> AsyncGenerator[FakeMessage, None]:
        if self.raise_flood_wait:
            err = FloodWaitError("A wait of 0 seconds is required")
            err.seconds = 0
            raise err
        for msg in self.messages[:limit]:
            yield msg


def test_input_peer_id_resolution() -> None:
    """Test extracting numeric IDs from peer objects."""
    assert _input_peer_id(FakePeerChannel(channel_id=10)) == 10
    assert _input_peer_id(FakePeerChat(chat_id=20)) == 20
    assert _input_peer_id(FakePeerUser(user_id=30)) == 30
    assert _input_peer_id(object()) is None


def test_fetch_jobs_success(monkeypatch: pytest.MonkeyPatch, tmp_path: Any) -> None:
    """Test successful job fetching flow."""
    mock_client = MockTelegramClient("session", 1, "hash")

    def mock_init(session: str, api_id: int, api_hash: str) -> Any:
        return mock_client

    monkeypatch.setattr("jobstack.telegram.auth.TelegramClient", mock_init)

    out_file = tmp_path / "jobs.json"

    async def run() -> None:
        jobs = await fetch_jobs(
            session_path="dummy",
            api_id=1,
            api_hash="hash",
            folder_name="HR",
            limit_per_channel=3,
            output_path=out_file,
            delay_seconds=0.0,
        )
        assert len(jobs) == 2
        assert jobs[0]["channel_id"] == 123
        assert jobs[0]["message_id"] == 1
        assert jobs[0]["text"] == "Job Post 1"
        assert jobs[0]["url"] == "https://t.me/chan1/1"
        assert jobs[0]["folder"] == "HR"
        assert jobs[1]["message_id"] == 3

        # Verify saved file
        with out_file.open(encoding="utf-8") as f:
            data = json.load(f)
            assert len(data) == 2
            assert data[0]["message_id"] == 1

    asyncio.run(run())


def test_fetch_jobs_unauthorized(monkeypatch: pytest.MonkeyPatch) -> None:
    """Test behavior when Telegram client is unauthorized."""
    mock_client = MockTelegramClient("session", 1, "hash")
    mock_client.authorized = False

    def mock_init(session: str, api_id: int, api_hash: str) -> Any:
        return mock_client

    monkeypatch.setattr("jobstack.telegram.auth.TelegramClient", mock_init)

    async def run() -> None:
        with pytest.raises(RuntimeError, match="client is not authorized"):
            await fetch_jobs(
                session_path="dummy",
                api_id=1,
                api_hash="hash",
                folder_name="HR",
                delay_seconds=0.0,
            )

    asyncio.run(run())


def test_fetch_jobs_flood_wait(monkeypatch: pytest.MonkeyPatch, tmp_path: Any) -> None:
    """Test handling of Telegram flood wait gracefully."""
    mock_client = MockTelegramClient("session", 1, "hash")
    mock_client.raise_flood_wait = True

    def mock_init(session: str, api_id: int, api_hash: str) -> Any:
        return mock_client

    monkeypatch.setattr("jobstack.telegram.auth.TelegramClient", mock_init)

    out_file = tmp_path / "jobs.json"

    async def run() -> None:
        jobs = await fetch_jobs(
            session_path="dummy",
            api_id=1,
            api_hash="hash",
            folder_name="HR",
            output_path=out_file,
            delay_seconds=0.0,
        )
        assert len(jobs) == 0

    asyncio.run(run())


def test_fetch_jobs_limit_channels(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Any
) -> None:
    """Test that limit_channels cuts the fetch process short."""
    mock_client = MockTelegramClient("session", 1, "hash")
    # Make both channel 1 and channel 2 part of folder HR
    mock_client.folders[0].include_peers.append(FakePeerChannel(channel_id=456))

    def mock_init(session: str, api_id: int, api_hash: str) -> Any:
        return mock_client

    monkeypatch.setattr("jobstack.telegram.auth.TelegramClient", mock_init)

    out_file = tmp_path / "jobs_limited.json"

    async def run() -> None:
        jobs = await fetch_jobs(
            session_path="dummy",
            api_id=1,
            api_hash="hash",
            folder_name="HR",
            limit_per_channel=3,
            output_path=out_file,
            delay_seconds=0.0,
            limit_channels=1,
        )
        # It should only fetch from 1 channel (Channel 1) which has 2 non-empty messages
        assert len(jobs) == 2
        assert all(j["channel_id"] == 123 for j in jobs)

    asyncio.run(run())
