"""Unit tests for the Telegram filtering and normalization module."""

from __future__ import annotations

import asyncio
import json
from typing import Any
from unittest.mock import patch

from jobstack.storage.db import get_connection, run_migrations
from jobstack.telegram.filter import filter_raw_telegram_posts
from jobstack.telegram.store import save_normalized_ads, save_raw_posts


def test_filter_raw_telegram_posts(tmp_path: Any) -> None:
    """Test filter_raw_telegram_posts calls execute_prompt and returns parsed items."""
    mock_raw_resp = json.dumps(
        {
            "items": [
                {
                    "source_fingerprint": "fp1",
                    "title": "Product Manager",
                    "company": "Yandex",
                    "responsibilities": "Product Manager job description",
                    "url": "https://t.me/c/1/1",
                    "location": "Moscow",
                    "work_mode": "remote",
                    "salary": {
                        "from_amount": 100000,
                        "to_amount": 150000,
                        "currency": "RUR",
                    },
                }
            ]
        }
    )

    posts = [
        {
            "fingerprint": "fp1",
            "published_at": "2026-07-02T12:00:00Z",
            "text": "Ищем PM в Яндекс для развития нового направления стриминга.",
            "url": "https://t.me/c/1/1",
            "channel_title": "Chan1",
            "channel_username": "chan_1",
        }
    ]

    async def run() -> None:
        conn = get_connection(tmp_path / "attempts.db")
        run_migrations(conn)
        with patch("jobstack.agent.prompt.execute_prompt") as mock_execute:
            mock_execute.return_value = mock_raw_resp
            results = await filter_raw_telegram_posts(
                posts,
                api_key="test-key",
                base_url="https://api.opencode.ai/v1",
                model="minimax-m3",
                prompt="filter prompt",
                run_id=1,
                attempt_conn=conn,
            )
        assert len(results) == 1
        assert results[0]["title"] == "Product Manager"
        assert results[0]["employer"] == "Yandex"
        assert (
            results[0]["body"]
            == "Ищем PM в Яндекс для развития нового направления стриминга."
        )
        assert results[0]["url"] == "https://t.me/c/1/1"
        assert results[0]["fingerprint"] == "fp1"
        user_content = mock_execute.call_args.args[4]
        assert user_content.startswith("Публикации для нормализации:")
        conn.close()

    asyncio.run(run())


def test_split_post_gets_distinct_stable_fingerprints(tmp_path: Any) -> None:
    """Two vacancies extracted from one source post remain independently storable."""
    import hashlib

    text1 = (
        "Ищем продакта и маркетолога в команду для запуска нового проекта. "
        "Подробности по ссылке: https://t.me/jobs/1"
    )
    fp1 = hashlib.sha256(text1.encode("utf-8")).hexdigest()

    posts = [
        {
            "channel_id": 12345,
            "message_id": 1,
            "folder": "inbox",
            "published_at": "2026-07-02T12:00:00Z",
            "text": text1,
            "url": "https://t.me/jobs/1",
        }
    ]
    response = json.dumps(
        {
            "items": [
                {
                    "source_fingerprint": fp1,
                    "title": "Product Manager",
                    "company": "Acme",
                    "responsibilities": "Развитие продукта",
                    "location": None,
                    "work_mode": "remote",
                    "salary": None,
                    "url": "https://invented.invalid/1",
                },
                {
                    "source_fingerprint": fp1,
                    "title": "Marketing Manager",
                    "company": "Acme",
                    "responsibilities": "Digital-маркетинг",
                    "location": None,
                    "work_mode": "hybrid",
                    "salary": None,
                    "url": None,
                },
            ]
        }
    )

    async def run() -> None:
        conn = get_connection(tmp_path / "attempts.db")
        run_migrations(conn)

        # First run: normalizes raw posts via LLM
        with patch("jobstack.agent.prompt.execute_prompt", return_value=response):
            first = await filter_raw_telegram_posts(
                posts,
                "key",
                "https://example.test/v1",
                "minimax-m3",
                "prompt",
                run_id=2,
                attempt_conn=conn,
            )

        # Persist first run to database to enable duplicate detection
        save_raw_posts(conn, posts)
        save_normalized_ads(conn, first)

        # Second run: duplicate text post but different fingerprint/URL
        posts2 = [
            {
                "channel_id": 12345,
                "message_id": 2,
                "folder": "inbox",
                "published_at": "2026-07-03T12:00:00Z",
                "text": (
                    "Ищем продакта и маркетолога в команду для запуска нового проекта. "
                    "Подробности по ссылке: https://t.me/jobs/2"
                ),
                "url": "https://t.me/jobs/2",
            }
        ]

        # Should clone ads and skip execute_prompt entirely
        with patch(
            "jobstack.agent.prompt.execute_prompt",
            side_effect=AssertionError("Should not call LLM"),
        ):
            second = await filter_raw_telegram_posts(
                posts2,
                "key",
                "https://example.test/v1",
                "minimax-m3",
                "prompt",
                run_id=3,
                attempt_conn=conn,
            )

        assert len(first) == 2
        assert len(second) == 2
        assert {item["fingerprint"] for item in first} != {
            item["fingerprint"] for item in second
        }
        assert {item["url"] for item in second} == {"https://t.me/jobs/2"}
        conn.close()

    asyncio.run(run())


def test_is_salary_empty() -> None:
    """Test _is_salary_empty helper returns correct boolean values."""
    from jobstack.telegram.filter import _is_salary_empty

    assert _is_salary_empty(None) is True
    assert _is_salary_empty("") is True
    assert _is_salary_empty({}) is True
    assert _is_salary_empty({"from_amount": None, "to_amount": None}) is True
    assert _is_salary_empty({"from_amount": 100}) is False
    assert _is_salary_empty({"to_amount": 200}) is False
    assert _is_salary_empty('{"from_amount": null, "to_amount": null}') is True
    assert _is_salary_empty('{"from_amount": 500}') is False
    assert _is_salary_empty("invalid-json") is True
