"""Shared retry with exponential backoff and jitter for external calls.

Consumers of HTTP, MTProto, and browser automation route transient failures
through these helpers so retry policy lives in one place.
"""

from __future__ import annotations

import asyncio
import logging
import random
import time
from collections.abc import Awaitable, Callable
from typing import TypeVar

logger = logging.getLogger(__name__)

T = TypeVar("T")


def retry_delay(
    attempt: int,
    base_delay: float = 1.0,
    max_delay: float = 30.0,
    jitter: bool = True,
) -> float:
    """Return the exponential backoff delay for ``attempt`` (1-based)."""
    delay = min(max_delay, base_delay * (2 ** (attempt - 1)))
    if jitter:
        delay *= random.uniform(0.5, 1.5)
    return delay


def _retry_delay_for_error(
    attempt: int,
    exc: Exception,
    base_delay: float,
    max_delay: float,
    jitter: bool,
    delay_for: Callable[[Exception], float | None] | None,
) -> float:
    """Compute the delay for ``exc``, preferring an error-specific hint."""
    delay = retry_delay(attempt, base_delay, max_delay, jitter)
    if delay_for is not None:
        hint = delay_for(exc)
        if hint is not None:
            delay = min(max_delay, hint)
    return delay


async def with_retry(
    operation: Callable[[], Awaitable[T]],
    *,
    attempts: int,
    base_delay: float = 1.0,
    max_delay: float = 30.0,
    jitter: bool = True,
    is_retryable: Callable[[Exception], bool] | None = None,
    delay_for: Callable[[Exception], float | None] | None = None,
    label: str = "operation",
) -> T:
    """Await ``operation``, retrying transient failures with backoff.

    Params:
        operation: Async call returning the awaited result.
        attempts: Maximum number of invocation attempts.
        base_delay: First backoff delay in seconds.
        max_delay: Upper bound for backoff delay in seconds.
        jitter: Randomize each delay by +/- 50%.
        is_retryable: Predicate selecting exceptions worth retrying.
        delay_for: Optional callback returning a delay in seconds specific
            to the raised exception (e.g. a flood-wait hint); the returned
            value is clamped to ``max_delay`` and used instead of backoff.
        label: Operation name used in retry log messages.

    Returns:
        The result of the first successful call.

    Raises:
        The last exception raised by ``operation`` once attempts are exhausted.
    """
    for attempt in range(1, attempts + 1):
        try:
            return await operation()
        except Exception as exc:
            if is_retryable is not None and not is_retryable(exc):
                raise
            if attempt >= attempts:
                raise exc
            delay = _retry_delay_for_error(
                attempt, exc, base_delay, max_delay, jitter, delay_for
            )
            logger.warning(
                "%s failed attempt %d/%d: %s; retrying in %.1fs",
                label,
                attempt,
                attempts,
                exc,
                delay,
            )
            await asyncio.sleep(delay)
    raise AssertionError("attempts must be at least 1")


def with_retry_sync(
    operation: Callable[[], T],
    *,
    attempts: int,
    base_delay: float = 1.0,
    max_delay: float = 30.0,
    jitter: bool = True,
    is_retryable: Callable[[Exception], bool] | None = None,
    delay_for: Callable[[Exception], float | None] | None = None,
    label: str = "operation",
) -> T:
    """Run ``operation`` synchronously, retrying transient failures with backoff.

    Params:
        operation: Call returning the result.
        attempts: Maximum number of invocation attempts.
        base_delay: First backoff delay in seconds.
        max_delay: Upper bound for backoff delay in seconds.
        jitter: Randomize each delay by +/- 50%.
        is_retryable: Predicate selecting exceptions worth retrying.
        delay_for: Optional callback returning a delay in seconds specific
            to the raised exception; clamped to ``max_delay`` and used instead
            of backoff.
        label: Operation name used in retry log messages.

    Returns:
        The result of the first successful call.

    Raises:
        The last exception raised by ``operation`` once attempts are exhausted.
    """
    for attempt in range(1, attempts + 1):
        try:
            return operation()
        except Exception as exc:
            if is_retryable is not None and not is_retryable(exc):
                raise
            if attempt >= attempts:
                raise exc
            delay = _retry_delay_for_error(
                attempt, exc, base_delay, max_delay, jitter, delay_for
            )
            logger.warning(
                "%s failed attempt %d/%d: %s; retrying in %.1fs",
                label,
                attempt,
                attempts,
                exc,
                delay,
            )
            time.sleep(delay)
    raise AssertionError("attempts must be at least 1")
