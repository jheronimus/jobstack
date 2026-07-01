"""Telegram raw post filtering and normalization using LLM.

Uses filter.txt prompt instruction to remove garbage, split multi-job posts,
and output clean normalized ads ready for DB storage.
"""

from __future__ import annotations

import json
import logging
from typing import Any

from jobstack.agent.prompt import execute_prompt

logger = logging.getLogger(__name__)


async def filter_raw_telegram_posts(
    posts: list[dict[str, Any]],
    api_key: str,
    base_url: str,
    model: str,
    prompt: str,
) -> list[dict[str, Any]]:
    """
    Filter out garbage and normalize raw Telegram posts using AI with filter.txt.

    Params:
        posts: Raw Telegram posts fetched from channels.
        api_key: API Key for AI service.
        base_url: Endpoint for AI service.
        model: AI model identifier.
        prompt: System prompt (filter.txt) content.

    Returns:
        List of normalized job ads ready for DB storage.
    """
    if not posts:
        return []

    # Map raw posts to simple representation for the filter
    # prompt to save context tokens.
    payload_posts = []
    for p in posts:
        payload_posts.append(
            {
                "fingerprint": p.get("fingerprint") or str(hash(p.get("text", ""))),
                "channel": p.get("channel_username") or p.get("channel_title") or "",
                "text": p.get("text") or "",
                "url": p.get("url") or "",
            }
        )

    user_content = f"Posts to filter:\n{json.dumps(payload_posts, ensure_ascii=False)}"
    try:
        raw_resp = await execute_prompt(api_key, base_url, model, prompt, user_content)
    except Exception as exc:  # noqa: BLE001
        logger.error("AI raw post filtering failed: %s", exc)
        return []

    # Clean code blocks and parse response JSON
    cleaned = _strip_json_code_fence(raw_resp.strip())
    try:
        data = json.loads(cleaned)
        items = data.get("items") or []
        if isinstance(items, list):
            return items
    except json.JSONDecodeError as exc:
        logger.error("Failed to parse filter response: %s. Response: %s", exc, raw_resp)

    return []


def _strip_json_code_fence(text: str) -> str:
    """Remove surrounding JSON markdown code fences if added by the model."""
    if text.startswith("```json") and text.endswith("```"):
        return text[7:-3].strip()
    if text.startswith("```") and text.endswith("```"):
        return text[3:-3].strip()
    return text
