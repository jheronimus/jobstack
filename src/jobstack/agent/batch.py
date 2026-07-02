"""Context-aware batching with isolated retries and persistent diagnostics."""

from __future__ import annotations

import logging
import sqlite3
import time
from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from typing import Generic, TypeVar

from jobstack.agent.attempts import AttemptEvent, record_attempt

RecordT = TypeVar("RecordT")
ResultT = TypeVar("ResultT")

logger = logging.getLogger(__name__)
REQUEST_OVERHEAD_TOKENS = 32
REASONING_RESERVE_TOKENS = 12_000
STRUCTURED_RECORD_TOKENS = 400


@dataclass(frozen=True)
class ContextBudget:
    """Model context ceiling after applying an operational safety ratio."""

    context_tokens: int = 512_000
    safety_ratio: float = 0.85
    max_output_tokens: int = 16_000

    def fits(self, input_tokens: int, output_tokens: int) -> bool:
        """Return whether the complete request stays inside the safe window."""
        return (
            output_tokens <= self.max_output_tokens
            and input_tokens + output_tokens
            <= int(self.context_tokens * self.safety_ratio)
        )


def estimate_tokens(text: str) -> int:
    """Conservatively estimate mixed Russian/English tokens from UTF-8 bytes."""
    return max(1, (len(text.encode("utf-8")) + 2) // 3)


def reserve_structured_output(record_count: int) -> int:
    """Reserve hidden reasoning plus the visible JSON generated per record."""
    return REASONING_RESERVE_TOKENS + record_count * STRUCTURED_RECORD_TOKENS


def estimate_request_tokens(
    system_prompt: str, custom_prompt: str, content: str
) -> int:
    """Estimate prompts, user content, roles, and chat request framing."""
    return (
        REQUEST_OVERHEAD_TOKENS
        + estimate_tokens(system_prompt)
        + estimate_tokens(custom_prompt)
        + estimate_tokens(content)
    )


def make_batches(
    records: list[RecordT],
    *,
    system_prompt: str,
    custom_prompt: str,
    serialize: Callable[[list[RecordT]], str],
    reserve_output: Callable[[int], int],
    budget: ContextBudget,
) -> list[list[RecordT]]:
    """Return the largest ordered record batches that fit the full request."""
    batches: list[list[RecordT]] = []
    current: list[RecordT] = []
    for record in records:
        candidate = [*current, record]
        content = serialize(candidate)
        fits = budget.fits(
            estimate_request_tokens(system_prompt, custom_prompt, content),
            reserve_output(len(candidate)),
        )
        if fits:
            current = candidate
            continue
        if not current:
            raise ValueError(
                "A single record cannot fit the configured context budget."
            )
        batches.append(current)
        current = [record]
        content = serialize(current)
        if not budget.fits(
            estimate_request_tokens(system_prompt, custom_prompt, content),
            reserve_output(1),
        ):
            raise ValueError(
                "A single record cannot fit the configured context budget."
            )
    if current:
        batches.append(current)
    return batches


async def run_json_batches(
    records: list[RecordT],
    *,
    system_prompt: str,
    custom_prompt: str,
    serialize: Callable[[list[RecordT]], str],
    reserve_output: Callable[[int], int],
    execute: Callable[[str, int], Awaitable[str]],
    parse: Callable[[str, list[RecordT]], list[ResultT]],
    fingerprint: Callable[[RecordT], str],
    budget: ContextBudget,
    run_id: int,
    stage: str,
    attempt_conn: sqlite3.Connection,
) -> list[ResultT]:
    """Execute safe batches, retry once, then recursively isolate failures."""
    initial = make_batches(
        records,
        system_prompt=system_prompt,
        custom_prompt=custom_prompt,
        serialize=serialize,
        reserve_output=reserve_output,
        budget=budget,
    )
    runner = _BatchRunner(
        system_prompt=system_prompt,
        custom_prompt=custom_prompt,
        serialize=serialize,
        reserve_output=reserve_output,
        execute=execute,
        parse=parse,
        fingerprint=fingerprint,
        run_id=run_id,
        stage=stage,
        attempt_conn=attempt_conn,
    )
    results: list[ResultT] = []
    for index, batch in enumerate(initial, start=1):
        results.extend(await runner.run(batch, f"{stage}-{index}"))
    return results


@dataclass
class _BatchRunner(Generic[RecordT, ResultT]):
    system_prompt: str
    custom_prompt: str
    serialize: Callable[[list[RecordT]], str]
    reserve_output: Callable[[int], int]
    execute: Callable[[str, int], Awaitable[str]]
    parse: Callable[[str, list[RecordT]], list[ResultT]]
    fingerprint: Callable[[RecordT], str]
    run_id: int
    stage: str
    attempt_conn: sqlite3.Connection

    async def run(self, batch: list[RecordT], batch_id: str) -> list[ResultT]:
        content = self.serialize(batch)
        input_tokens = estimate_request_tokens(
            self.system_prompt, self.custom_prompt, content
        )
        output_tokens = self.reserve_output(len(batch))
        fingerprints = [self.fingerprint(record) for record in batch]
        for attempt in (1, 2):
            started = time.monotonic()
            raw: str | None = None
            try:
                raw = await self.execute(content, output_tokens)
                parsed = self.parse(raw, batch)
            except Exception as exc:  # noqa: BLE001
                action = _failure_action(attempt, len(batch))
                _record(
                    self.attempt_conn,
                    run_id=self.run_id,
                    stage=self.stage,
                    batch_id=batch_id,
                    attempt=attempt,
                    fingerprints=fingerprints,
                    input_tokens=input_tokens,
                    output_tokens=output_tokens,
                    started=started,
                    action=action,
                    outcome="failed",
                    reason="request_or_parse_error",
                    error=exc,
                    response=raw,
                )
                if attempt == 1:
                    continue
                if len(batch) == 1:
                    return []
                middle = len(batch) // 2
                left = await self.run(batch[:middle], f"{batch_id}.L")
                right = await self.run(batch[middle:], f"{batch_id}.R")
                return [*left, *right]
            _record(
                self.attempt_conn,
                run_id=self.run_id,
                stage=self.stage,
                batch_id=batch_id,
                attempt=attempt,
                fingerprints=fingerprints,
                input_tokens=input_tokens,
                output_tokens=output_tokens,
                started=started,
                action="complete",
                outcome="success",
                response=raw,
            )
            return parsed
        return []


def _failure_action(attempt: int, batch_size: int) -> str:
    if attempt == 1:
        return "repeat"
    return "subdivide" if batch_size > 1 else "omit"


def _record(
    conn: sqlite3.Connection,
    *,
    run_id: int,
    stage: str,
    batch_id: str,
    attempt: int,
    fingerprints: list[str],
    input_tokens: int,
    output_tokens: int,
    started: float,
    action: str,
    outcome: str,
    reason: str | None = None,
    error: Exception | None = None,
    response: str | None = None,
) -> None:
    duration_ms = round((time.monotonic() - started) * 1000)
    record_attempt(
        conn,
        AttemptEvent(
            run_id=run_id,
            stage=stage,
            batch_id=batch_id,
            attempt=attempt,
            fingerprints=fingerprints,
            item_count=len(fingerprints),
            input_tokens=input_tokens,
            reserved_output_tokens=output_tokens,
            duration_ms=duration_ms,
            reason=reason,
            action=action,
            outcome=outcome,
            error_type=type(error).__name__ if error else None,
            error_message=str(error) if error else None,
            response_excerpt=response if error else None,
        ),
    )
    logger.info(
        "AI attempt stage=%s batch=%s attempt=%s action=%s outcome=%s items=%s",
        stage,
        batch_id,
        attempt,
        action,
        outcome,
        len(fingerprints),
    )
