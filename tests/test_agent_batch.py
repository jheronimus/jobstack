"""Tests for context-aware AI batching and retry isolation."""

from __future__ import annotations

import asyncio
import json
from typing import Any

import pytest

from jobstack.agent.batch import (
    ContextBudget,
    estimate_request_tokens,
    estimate_tokens,
    make_batches,
    reserve_structured_output,
    run_json_batches,
)
from jobstack.storage.db import get_connection, run_migrations


def _serialize(records: list[dict[str, str]]) -> str:
    return json.dumps(records)


def test_budget_counts_prompts_and_reserved_output() -> None:
    records = [{"fingerprint": "a", "text": "x" * 40}]
    budget = ContextBudget(context_tokens=50, safety_ratio=1.0)

    with pytest.raises(ValueError, match="cannot fit"):
        make_batches(
            records,
            system_prompt="s" * 60,
            custom_prompt="c" * 30,
            serialize=_serialize,
            reserve_output=lambda _count: 10,
            budget=budget,
        )


def test_request_estimate_includes_chat_envelope() -> None:
    estimated = estimate_request_tokens("system", "custom", "content")

    assert estimated > sum(
        estimate_tokens(value) for value in ("system", "custom", "content")
    )


def test_structured_output_reserves_reasoning_and_per_record_tokens() -> None:
    assert reserve_structured_output(1) == 12_400
    assert reserve_structured_output(10) == 16_000


def test_make_batches_uses_largest_ordered_batch() -> None:
    records = [{"fingerprint": str(i), "text": "данные" * 8} for i in range(3)]
    budget = ContextBudget(context_tokens=300, safety_ratio=1.0)

    batches = make_batches(
        records,
        system_prompt="правила",
        custom_prompt="",
        serialize=_serialize,
        reserve_output=lambda count: count * 5,
        budget=budget,
    )

    assert [item["fingerprint"] for item in batches[0]] == ["0", "1"]
    assert [item["fingerprint"] for item in batches[1]] == ["2"]


def test_make_batches_respects_effective_output_ceiling() -> None:
    records = [{"fingerprint": str(i), "text": "job"} for i in range(5)]
    budget = ContextBudget(
        context_tokens=10_000,
        safety_ratio=1.0,
        max_output_tokens=40,
    )

    batches = make_batches(
        records,
        system_prompt="rules",
        custom_prompt="",
        serialize=_serialize,
        reserve_output=lambda count: count * 20,
        budget=budget,
    )

    assert [[item["fingerprint"] for item in batch] for batch in batches] == [
        ["0", "1"],
        ["2", "3"],
        ["4"],
    ]


def test_run_json_batches_retries_then_succeeds(tmp_path: Any) -> None:
    conn = get_connection(tmp_path / "attempts.db")
    run_migrations(conn)
    calls = 0

    async def execute(_content: str, _max_tokens: int) -> str:
        nonlocal calls
        calls += 1
        if calls == 1:
            raise RuntimeError("temporary")
        return '{"items": [{"fingerprint": "a"}]}'

    def parse(raw: str, _records: list[dict[str, str]]) -> list[dict[str, str]]:
        return list(json.loads(raw)["items"])

    result = asyncio.run(
        run_json_batches(
            [{"fingerprint": "a", "text": "job"}],
            system_prompt="rules",
            custom_prompt="",
            serialize=_serialize,
            reserve_output=lambda _count: 20,
            execute=execute,
            parse=parse,
            fingerprint=lambda item: item["fingerprint"],
            budget=ContextBudget(1000, 1.0),
            run_id=4,
            stage="classify",
            attempt_conn=conn,
        )
    )

    assert result == [{"fingerprint": "a"}]
    rows = conn.execute(
        "SELECT attempt, action, outcome FROM ai_attempts ORDER BY id"
    ).fetchall()
    assert [tuple(row) for row in rows] == [
        (1, "repeat", "failed"),
        (2, "complete", "success"),
    ]
    conn.close()


def test_run_json_batches_subdivides_failed_batch(tmp_path: Any) -> None:
    conn = get_connection(tmp_path / "attempts.db")
    run_migrations(conn)
    calls: list[list[str]] = []

    async def execute(content: str, _max_tokens: int) -> str:
        fingerprints = [item["fingerprint"] for item in json.loads(content)]
        calls.append(fingerprints)
        if len(fingerprints) > 1:
            raise ValueError("bad combined response")
        return json.dumps({"items": [{"fingerprint": fingerprints[0]}]})

    def parse(raw: str, _records: list[dict[str, str]]) -> list[dict[str, str]]:
        return list(json.loads(raw)["items"])

    result = asyncio.run(
        run_json_batches(
            [
                {"fingerprint": "a", "text": "one"},
                {"fingerprint": "b", "text": "two"},
            ],
            system_prompt="rules",
            custom_prompt="",
            serialize=_serialize,
            reserve_output=lambda count: count * 20,
            execute=execute,
            parse=parse,
            fingerprint=lambda item: item["fingerprint"],
            budget=ContextBudget(1000, 1.0),
            run_id=5,
            stage="normalize",
            attempt_conn=conn,
        )
    )

    assert [item["fingerprint"] for item in result] == ["a", "b"]
    assert calls == [["a", "b"], ["a", "b"], ["a"], ["b"]]
    actions = [
        row[0] for row in conn.execute("SELECT action FROM ai_attempts ORDER BY id")
    ]
    assert actions == ["repeat", "subdivide", "complete", "complete"]
    conn.close()
