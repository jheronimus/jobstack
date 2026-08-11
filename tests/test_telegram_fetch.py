"""Tests for the Telegram fetch module."""

from __future__ import annotations

import asyncio
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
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
                date=datetime(2026, 7, 2, 12, 0, tzinfo=timezone.utc),
            ),
            FakeMessage(
                id=2,
                text="   ",
                date=datetime(2026, 7, 2, 12, 5, tzinfo=timezone.utc),
            ),
            FakeMessage(
                id=3,
                text="Job Post 2",
                date=datetime(2026, 7, 2, 12, 10, tzinfo=timezone.utc),
            ),
        ]
        self.messages_by_channel = {123: self.messages}
        self.raise_flood_wait = False
        self.failing_channels: set[int] = set()
        self.disconnect_times = 0

    def is_connected(self) -> bool:
        return self.connected

    async def connect(self) -> None:
        self.connected = True

    async def disconnect(self) -> None:
        self.connected = False

    async def is_user_authorized(self) -> bool:
        return self.authorized

    async def __call__(self, request: Any) -> Any:
        return FakeDialogFiltersResult(filters=self.folders)

    async def iter_dialogs(self) -> AsyncGenerator[FakeDialog, None]:
        if self.disconnect_times > 0:
            self.disconnect_times -= 1
            self.connected = False
            raise ConnectionError("Cannot send requests while disconnected")
        for d in self.dialogs:
            yield d

    async def iter_messages(
        self,
        dialog: Any,
        limit: int | None,
        min_id: int = 0,
    ) -> AsyncGenerator[FakeMessage, None]:
        if self.raise_flood_wait or dialog.entity.id in self.failing_channels:
            err = FloodWaitError("A wait of 0 seconds is required")
            err.seconds = 0
            raise err
        messages = sorted(
            self.messages_by_channel.get(dialog.entity.id, []),
            key=lambda message: message.id,
            reverse=True,
        )
        eligible = [message for message in messages if message.id > min_id]
        for msg in eligible if limit is None else eligible[:limit]:
            yield msg


def test_input_peer_id_resolution() -> None:
    """Test extracting numeric IDs from peer objects."""
    assert _input_peer_id(FakePeerChannel(channel_id=10)) == 10
    assert _input_peer_id(FakePeerChat(chat_id=20)) == 20
    assert _input_peer_id(FakePeerUser(user_id=30)) == 30
    assert _input_peer_id(object()) is None


def test_fetch_jobs_bootstraps_every_channel(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Any
) -> None:
    """Fetch the 24-hour bootstrap window from every folder channel."""
    mock_client = MockTelegramClient("session", 1, "hash")
    mock_client.folders[0].include_peers.append(FakePeerChannel(channel_id=456))
    cutoff = datetime(2026, 7, 2, 11, 0, tzinfo=timezone.utc)
    mock_client.messages_by_channel = {
        123: [
            FakeMessage(3, "Job Post 1", cutoff + timedelta(hours=1)),
            FakeMessage(2, "  ", cutoff + timedelta(minutes=30)),
            FakeMessage(1, "Too old", cutoff - timedelta(seconds=1)),
        ],
        456: [
            FakeMessage(20, "", cutoff + timedelta(hours=2)),
            FakeMessage(19, "Job Post 2", cutoff + timedelta(hours=1)),
        ],
    }

    def mock_init(session: str, api_id: int, api_hash: str) -> Any:
        return mock_client

    monkeypatch.setattr("jobstack.telegram.auth.TelegramClient", mock_init)

    async def run() -> None:
        result = await fetch_jobs(
            session_path="dummy",
            api_id=1,
            api_hash="hash",
            checkpoints={},
            bootstrap_since=cutoff,
            delay_seconds=0.0,
        )
        assert [job["message_id"] for job in result.posts] == [3, 19]
        assert result.posts[0]["url"] == "https://t.me/chan1/3"
        assert result.posts[0]["folder"] == "HR"
        assert result.checkpoints == {123: 3, 456: 20}
        assert result.discovered_channels == 2
        assert result.failed_channels == []

    asyncio.run(run())


def test_fetch_jobs_has_no_incremental_message_cap(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Any
) -> None:
    """Fetch every message newer than the durable channel checkpoint."""
    mock_client = MockTelegramClient("session", 1, "hash")
    now = datetime(2026, 7, 2, 12, 0, tzinfo=timezone.utc)
    mock_client.messages_by_channel = {
        123: [FakeMessage(i, f"Post {i}", now) for i in range(1, 151)]
    }
    monkeypatch.setattr(
        "jobstack.telegram.auth.TelegramClient",
        lambda session, api_id, api_hash: mock_client,
    )

    async def run() -> None:
        result = await fetch_jobs(
            session_path="dummy",
            api_id=1,
            api_hash="hash",
            checkpoints={123: 20},
            bootstrap_since=now - timedelta(hours=24),
            delay_seconds=0.0,
        )
        assert len(result.posts) == 130
        assert {post["message_id"] for post in result.posts} == set(range(21, 151))
        assert result.checkpoints == {123: 150}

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
                checkpoints={},
                bootstrap_since=datetime.now(timezone.utc) - timedelta(hours=24),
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

    async def run() -> None:
        result = await fetch_jobs(
            session_path="dummy",
            api_id=1,
            api_hash="hash",
            checkpoints={},
            bootstrap_since=datetime.now(timezone.utc) - timedelta(hours=24),
            delay_seconds=0.0,
        )
        assert result.posts == []
        assert result.failed_channels == [123]

    asyncio.run(run())


def test_fetch_jobs_isolates_failed_channel(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Any
) -> None:
    """Continue fetching other channels when one channel remains unavailable."""
    mock_client = MockTelegramClient("session", 1, "hash")
    mock_client.folders[0].include_peers.append(FakePeerChannel(channel_id=456))
    mock_client.failing_channels = {123}
    now = datetime(2026, 7, 2, 12, tzinfo=timezone.utc)
    mock_client.messages_by_channel[456] = [FakeMessage(9, "Available", now)]
    monkeypatch.setattr(
        "jobstack.telegram.auth.TelegramClient",
        lambda session, api_id, api_hash: mock_client,
    )

    async def run() -> None:
        result = await fetch_jobs(
            session_path="dummy",
            api_id=1,
            api_hash="hash",
            checkpoints={123: 5},
            bootstrap_since=now - timedelta(hours=24),
            delay_seconds=0.0,
        )
        assert result.failed_channels == [123]
        assert result.checkpoints == {456: 9}
        assert [post["message_id"] for post in result.posts] == [9]

    asyncio.run(run())


def test_fetch_jobs_multiple_folders_mapping(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Any
) -> None:
    """Fetch from multiple folders, defaulting duplicate channels to 'shared'."""
    mock_client = MockTelegramClient("session", 1, "hash")
    mock_client.folders = [
        FakeDialogFilter(
            title="FolderA",
            include_peers=[
                FakePeerChannel(channel_id=123),
                FakePeerChannel(channel_id=789),
            ],
        ),
        FakeDialogFilter(
            title="FolderB",
            include_peers=[
                FakePeerChannel(channel_id=456),
                FakePeerChannel(channel_id=789),
            ],
        ),
    ]
    mock_client.dialogs = [
        FakeDialog(name="Chan 123", entity=FakeEntity(id=123, username="chan123")),
        FakeDialog(name="Chan 456", entity=FakeEntity(id=456, username="chan456")),
        FakeDialog(name="Chan 789", entity=FakeEntity(id=789, username="chan789")),
    ]
    now = datetime(2026, 7, 2, 12, tzinfo=timezone.utc)
    mock_client.messages_by_channel = {
        123: [FakeMessage(1, "Post A", now)],
        456: [FakeMessage(2, "Post B", now)],
        789: [FakeMessage(3, "Post C", now)],
    }

    monkeypatch.setattr(
        "jobstack.telegram.auth.TelegramClient",
        lambda session, api_id, api_hash: mock_client,
    )

    async def run() -> None:
        result = await fetch_jobs(
            session_path="dummy",
            api_id=1,
            api_hash="hash",
            checkpoints={},
            bootstrap_since=now - timedelta(hours=24),
            delay_seconds=0.0,
        )
        posts_by_id = {post["message_id"]: post for post in result.posts}
        assert posts_by_id[1]["folder"] == "FolderA"
        assert posts_by_id[2]["folder"] == "FolderB"
        assert posts_by_id[3]["folder"] == "shared"

    asyncio.run(run())


def test_fetch_jobs_reconnects_disconnected_shared_client() -> None:
    """Reconnect a shared client whose connection dropped before reusing it."""
    mock_client = MockTelegramClient("session", 1, "hash")
    mock_client.connected = False
    now = datetime(2026, 7, 2, 12, tzinfo=timezone.utc)
    mock_client.messages_by_channel = {123: [FakeMessage(1, "Post", now)]}

    async def run() -> None:
        result = await fetch_jobs(
            session_path="dummy",
            api_id=1,
            api_hash="hash",
            checkpoints={},
            bootstrap_since=now - timedelta(hours=24),
            delay_seconds=0.0,
            client=mock_client,
        )
        assert mock_client.connected is True
        assert [post["message_id"] for post in result.posts] == [1]
        assert result.checkpoints == {123: 1}

    asyncio.run(run())


def test_fetch_jobs_retries_once_after_disconnect() -> None:
    """Recover when the shared client drops mid-fetch by reconnecting once."""
    mock_client = MockTelegramClient("session", 1, "hash")
    mock_client.disconnect_times = 1
    now = datetime(2026, 7, 2, 12, tzinfo=timezone.utc)
    mock_client.messages_by_channel = {123: [FakeMessage(7, "Post", now)]}

    async def run() -> None:
        result = await fetch_jobs(
            session_path="dummy",
            api_id=1,
            api_hash="hash",
            checkpoints={},
            bootstrap_since=now - timedelta(hours=24),
            delay_seconds=0.0,
            client=mock_client,
        )
        assert [post["message_id"] for post in result.posts] == [7]
        assert result.checkpoints == {123: 7}

    asyncio.run(run())
