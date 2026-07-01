"""Unit tests for the digest classification and filtering module."""

from __future__ import annotations

import asyncio
import json
from typing import Any
from unittest.mock import MagicMock, patch

from jobstack.agent.prompt import execute_prompt
from jobstack.digest.classify import (
    filter_and_classify_ads,
    is_deterministically_rejected,
)
from jobstack.storage.db import get_connection, run_migrations
from jobstack.telegram.store import _compute_fingerprint, save_normalized_ads


def test_deterministic_rejection() -> None:
    """Test deterministic filters reject roundups and non-jobs, but keep vacancies."""
    # Reject roundups by title
    assert (
        is_deterministically_rejected("Дайджест вакансий за неделю", "Некоторый текст")
        is True
    )
    # Do not reject roundups if the keyword is only in body
    assert is_deterministically_rejected("", "Дайджест вакансий за неделю") is False

    webinar_no_job = "Завтра вебинар по маркетингу. Ждем всех."
    assert is_deterministically_rejected("", webinar_no_job) is True
    webinar_with_job = "Вебинар. Требуется менеджер, отклик на hr@co.com"
    assert is_deterministically_rejected("", webinar_with_job) is False
    assert (
        is_deterministically_rejected("", "Ищем Product Manager на удаленку.") is False
    )
    assert is_deterministically_rejected("", "   ") is True


def test_execute_prompt_api_call() -> None:
    """Test execute_prompt calls urllib and parses choices format successfully."""
    mock_response = MagicMock()
    mock_response.read.return_value = json.dumps(
        {"choices": [{"message": {"content": "completions raw text response"}}]}
    ).encode("utf-8")

    async def run() -> None:
        with patch("urllib.request.urlopen") as mock_urlopen:
            mock_urlopen.return_value.__enter__.return_value = mock_response
            result = await execute_prompt(
                api_key="test-key",
                base_url="https://api.opencode.ai/v1",
                model="minimax-m3",
                system_prompt="system context",
                user_content="user message",
            )
        assert result == "completions raw text response"

    asyncio.run(run())


def test_filter_and_classify_ads(tmp_path: Any) -> None:
    """Test loading from DB, screening out garbage, and returning LLM predictions."""
    conn = get_connection(tmp_path / "test.db")
    run_migrations(conn)

    posts = [
        {
            "published_at": "2026-07-02T12:00:00Z",
            # Will be deterministically rejected
            "text": "Завтра вебинар по маркетингу. Ждем всех.",
            "url": "https://t.me/c/1/1",
            "channel_title": "Chan1",
            "channel_username": "chan_1",
        },
        {
            "published_at": "2026-07-02T12:05:00Z",
            "text": "Ищем Product Manager. Отклик @hr.",  # Fits strong
            "url": "https://t.me/c/1/2",
            "channel_title": "Chan1",
            "channel_username": "chan_1",
        },
    ]

    save_normalized_ads(conn, posts)
    fp_strong = _compute_fingerprint(posts[1]["text"])

    mock_raw_completions = json.dumps(
        {
            "items": [
                {
                    "fingerprint": fp_strong,
                    "fit": "strong",
                    "track": "pivot",
                    "score": 95,
                    "reasons": ["fits well"],
                    "risks": [],
                    "industry": "other",
                }
            ]
        }
    )

    async def run() -> None:
        with patch("jobstack.digest.classify.execute_prompt") as mock_execute:
            mock_execute.return_value = mock_raw_completions
            results = await filter_and_classify_ads(
                conn,
                api_key="test-key",
                base_url="https://api.opencode.ai/v1",
                model="minimax-m3",
                prompt="system prompt",
            )
        assert len(results) == 1
        assert results[0]["fit"] == "strong"
        assert results[0]["score"] == 95

        cursor = conn.cursor()
        cursor.execute("SELECT * FROM ads;")
        rows = cursor.fetchall()
        assert len(rows) == 2
        assert "fit" not in rows[0].keys()
        assert "score" not in rows[0].keys()

    try:
        asyncio.run(run())
    finally:
        conn.close()
