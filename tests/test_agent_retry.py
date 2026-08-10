"""Tests for shared retry with backoff and jitter."""

from __future__ import annotations

import asyncio

import pytest

import jobstack.agent.retry as retry_module
from jobstack.agent.retry import retry_delay, with_retry, with_retry_sync


def test_retry_delay_grows_exponentially_without_jitter() -> None:
    assert retry_delay(1, jitter=False) == 1.0
    assert retry_delay(2, jitter=False) == 2.0
    assert retry_delay(3, jitter=False) == 4.0
    assert retry_delay(10, base_delay=1.0, max_delay=30.0, jitter=False) == 30.0


def test_retry_delay_jitter_stays_within_bounds() -> None:
    for attempt in range(1, 6):
        delay = retry_delay(attempt, base_delay=1.0, max_delay=30.0, jitter=True)
        ceiling = min(30.0, 2 ** (attempt - 1))
        assert 0.5 * ceiling <= delay <= 1.5 * ceiling


def test_with_retry_returns_on_first_success() -> None:
    async def ok() -> str:
        return "ok"

    assert asyncio.run(with_retry(ok, attempts=3)) == "ok"


def test_with_retry_retries_then_succeeds() -> None:
    calls = 0

    async def flaky() -> str:
        nonlocal calls
        calls += 1
        if calls < 3:
            raise ValueError("transient")
        return "recovered"

    result = asyncio.run(
        with_retry(
            flaky,
            attempts=3,
            jitter=False,
            is_retryable=lambda exc: isinstance(exc, ValueError),
        )
    )

    assert result == "recovered"
    assert calls == 3


def test_with_retry_exhausts_attempts_and_raises_last_error() -> None:
    async def failing() -> str:
        raise RuntimeError("always")

    with pytest.raises(RuntimeError, match="always"):
        asyncio.run(with_retry(failing, attempts=2, jitter=False))


def test_with_retry_raises_immediately_on_non_retryable() -> None:
    async def failing() -> str:
        raise KeyError("fatal")

    with pytest.raises(KeyError, match="fatal"):
        asyncio.run(
            with_retry(
                failing,
                attempts=3,
                is_retryable=lambda exc: isinstance(exc, ValueError),
            )
        )


def test_with_retry_uses_error_specific_delay_hint(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    calls = 0
    sleeps: list[float] = []

    async def recorded_sleep(delay: float) -> None:
        sleeps.append(delay)

    async def flaky() -> str:
        nonlocal calls
        calls += 1
        if calls < 2:
            raise ValueError("rate limited")
        return "done"

    monkeypatch.setattr(retry_module.asyncio, "sleep", recorded_sleep)
    result = asyncio.run(
        with_retry(
            flaky,
            attempts=2,
            max_delay=10.0,
            delay_for=lambda exc: 7.5 if isinstance(exc, ValueError) else None,
        )
    )

    assert result == "done"
    assert sleeps == [7.5]


def test_with_retry_sync_retries_then_succeeds() -> None:
    calls = 0

    def flaky() -> str:
        nonlocal calls
        calls += 1
        if calls < 3:
            raise ConnectionError("transient")
        return "recovered"

    result = with_retry_sync(
        flaky,
        attempts=3,
        jitter=False,
        is_retryable=lambda exc: isinstance(exc, ConnectionError),
    )

    assert result == "recovered"
    assert calls == 3


def test_with_retry_sync_exhausts_attempts_and_raises_last_error() -> None:
    def failing() -> str:
        raise TimeoutError("always")

    with pytest.raises(TimeoutError, match="always"):
        with_retry_sync(failing, attempts=2, jitter=False)


def test_with_retry_sync_raises_immediately_on_non_retryable() -> None:
    def failing() -> str:
        raise TypeError("fatal")

    with pytest.raises(TypeError, match="fatal"):
        with_retry_sync(
            failing,
            attempts=3,
            is_retryable=lambda exc: isinstance(exc, ValueError),
        )


def test_with_retry_sync_uses_error_specific_delay_hint(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    calls = 0
    sleeps: list[float] = []

    def recorded_sleep(delay: float) -> None:
        sleeps.append(delay)

    def flaky() -> str:
        nonlocal calls
        calls += 1
        if calls < 2:
            raise ConnectionError("rate limited")
        return "done"

    monkeypatch.setattr(retry_module.time, "sleep", recorded_sleep)
    result = with_retry_sync(
        flaky,
        attempts=2,
        max_delay=10.0,
        delay_for=lambda exc: 7.5 if isinstance(exc, ConnectionError) else None,
    )

    assert result == "done"
    assert sleeps == [7.5]
