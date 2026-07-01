"""Unit tests for the Telegram filtering and normalization module."""

from __future__ import annotations

import asyncio
import json
from unittest.mock import patch

from jobstack.telegram.filter import filter_raw_telegram_posts


def test_filter_raw_telegram_posts() -> None:
    """Test filter_raw_telegram_posts calls execute_prompt and returns parsed items."""
    mock_raw_resp = json.dumps(
        {
            "items": [
                {
                    "fingerprint": "fp1",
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
            "published_at": "2026-07-02T12:00:00Z",
            "text": "Ищем PM в Яндекс...",
            "url": "https://t.me/c/1/1",
            "channel_title": "Chan1",
            "channel_username": "chan_1",
        }
    ]

    async def run() -> None:
        with patch("jobstack.telegram.filter.execute_prompt") as mock_execute:
            mock_execute.return_value = mock_raw_resp
            results = await filter_raw_telegram_posts(
                posts,
                api_key="test-key",
                base_url="https://api.opencode.ai/v1",
                model="minimax-m3",
                prompt="filter prompt",
            )
        assert len(results) == 1
        assert results[0]["title"] == "Product Manager"
        assert results[0]["company"] == "Yandex"

    asyncio.run(run())
