"""Unit tests for the Telegram filtering and normalization module."""

from __future__ import annotations

import asyncio
import json
from typing import Any
from unittest.mock import patch

from jobstack.storage.db import get_connection, run_migrations
from jobstack.telegram.filter import filter_raw_telegram_posts


def test_filter_raw_telegram_posts(tmp_path: Any) -> None:
    """Test filter_raw_telegram_posts calls execute_prompt and returns parsed items."""
    mock_raw_resp = json.dumps(
        {
            "items": [
                {
                    "source_fingerprint": "fp1",
                    "title": "Product Manager",
                    "company": "Yandex",
                    "description": "Product Manager job description",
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
            "text": "Ищем PM в Яндекс...",
            "url": "https://t.me/c/1/1",
            "channel_title": "Chan1",
            "channel_username": "chan_1",
        }
    ]

    async def run() -> None:
        conn = get_connection(tmp_path / "attempts.db")
        run_migrations(conn)
        with patch("jobstack.telegram.filter.execute_prompt") as mock_execute:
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
        assert results[0]["body"] == "Ищем PM в Яндекс..."
        assert results[0]["url"] == "https://t.me/c/1/1"
        assert results[0]["fingerprint"] == "fp1"
        user_content = mock_execute.call_args.args[4]
        assert user_content.startswith("Публикации для нормализации:")
        conn.close()

    asyncio.run(run())


def test_split_post_gets_distinct_stable_fingerprints(tmp_path: Any) -> None:
    """Two vacancies extracted from one source post remain independently storable."""
    posts = [
        {
            "fingerprint": "source-1",
            "published_at": "2026-07-02T12:00:00Z",
            "text": "Ищем продакта и маркетолога",
            "url": "https://t.me/jobs/1",
        }
    ]
    response = json.dumps(
        {
            "items": [
                {
                    "source_fingerprint": "source-1",
                    "title": "Product Manager",
                    "company": "Acme",
                    "description": "Развитие продукта",
                    "location": None,
                    "work_mode": "remote",
                    "salary": None,
                    "url": "https://invented.invalid/1",
                },
                {
                    "source_fingerprint": "source-1",
                    "title": "Marketing Manager",
                    "company": "Acme",
                    "description": "Digital-маркетинг",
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
        with patch("jobstack.telegram.filter.execute_prompt", return_value=response):
            first = await filter_raw_telegram_posts(
                posts,
                "key",
                "https://example.test/v1",
                "minimax-m3",
                "prompt",
                run_id=2,
                attempt_conn=conn,
            )
            second = await filter_raw_telegram_posts(
                posts,
                "key",
                "https://example.test/v1",
                "minimax-m3",
                "prompt",
                run_id=3,
                attempt_conn=conn,
            )
        assert len({item["fingerprint"] for item in first}) == 2
        assert [item["fingerprint"] for item in first] == [
            item["fingerprint"] for item in second
        ]
        assert {item["url"] for item in first} == {"https://t.me/jobs/1"}
        conn.close()

    asyncio.run(run())
