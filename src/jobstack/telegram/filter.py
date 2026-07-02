"""Telegram raw post filtering and normalization using LLM.

Uses filter.txt prompt instruction to remove garbage, split multi-job posts,
and output clean normalized ads ready for DB storage.
"""

from __future__ import annotations

import hashlib
import json
import logging
import sqlite3
from typing import Any

from jobstack.agent.batch import (
    ContextBudget,
    reserve_structured_output,
    run_json_batches,
)
from jobstack.agent.prompt import execute_prompt

logger = logging.getLogger(__name__)


async def filter_raw_telegram_posts(
    posts: list[dict[str, Any]],
    api_key: str,
    base_url: str,
    model: str,
    prompt: str,
    *,
    run_id: int,
    attempt_conn: sqlite3.Connection,
    custom_prompt: str = "",
    budget: ContextBudget | None = None,
    stage: str = "normalize",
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

    prepared = [_prepare_post(post) for post in posts]

    def serialize(batch: list[dict[str, Any]]) -> str:
        payload = [item["payload"] for item in batch]
        return "Публикации для нормализации:\n" + json.dumps(
            payload, ensure_ascii=False
        )

    async def execute(content: str, max_tokens: int) -> str:
        system_prompt = f"{prompt}\n\n{custom_prompt}".strip()
        return await execute_prompt(
            api_key,
            base_url,
            model,
            system_prompt,
            content,
            timeout=180.0,
            max_tokens=max_tokens,
            json_mode=True,
        )

    return await run_json_batches(
        prepared,
        system_prompt=prompt,
        custom_prompt=custom_prompt,
        serialize=serialize,
        reserve_output=reserve_structured_output,
        execute=execute,
        parse=_parse_normalization_response,
        fingerprint=lambda item: str(item["source_fingerprint"]),
        budget=budget or ContextBudget(),
        run_id=run_id,
        stage=stage,
        attempt_conn=attempt_conn,
    )


def _prepare_post(post: dict[str, Any]) -> dict[str, Any]:
    text = str(post.get("text") or "")
    source_fingerprint = str(
        post.get("fingerprint") or hashlib.sha256(text.encode()).hexdigest()
    )
    return {
        "source_fingerprint": source_fingerprint,
        "raw": post,
        "payload": {
            "source_fingerprint": source_fingerprint,
            "channel": post.get("channel_username") or post.get("channel_title") or "",
            "text": text,
            "url": post.get("url") or "",
        },
    }


def _parse_normalization_response(
    raw_resp: str, prepared: list[dict[str, Any]]
) -> list[dict[str, Any]]:
    cleaned = _strip_json_code_fence(raw_resp.strip())
    data = json.loads(cleaned)
    items = data.get("items")
    if not isinstance(items, list):
        raise ValueError("Model response must contain an items list.")
    sources = {str(item["source_fingerprint"]): item["raw"] for item in prepared}
    indexes: dict[str, int] = {}
    normalized: list[dict[str, Any]] = []
    for item in items:
        if not isinstance(item, dict):
            raise ValueError("Each normalized item must be an object.")
        source_fp = item.get("source_fingerprint")
        if not isinstance(source_fp, str) or source_fp not in sources:
            raise ValueError("Normalized item has an unknown source fingerprint.")
        title = item.get("title")
        if not isinstance(title, str) or not title.strip():
            raise ValueError("Normalized item has no job-position title.")
        index = indexes.get(source_fp, 0)
        indexes[source_fp] = index + 1
        normalized.append(_ground_item(item, sources[source_fp], source_fp, index))
    return normalized


def _ground_item(
    item: dict[str, Any], raw: dict[str, Any], source_fp: str, index: int
) -> dict[str, Any]:
    title = str(item["title"]).strip()
    identity = f"{source_fp}\0{title.casefold()}\0{index}"
    fingerprint = (
        source_fp if index == 0 else hashlib.sha256(identity.encode()).hexdigest()
    )
    return {
        "fingerprint": fingerprint,
        "source_fingerprint": source_fp,
        "source": "telegram",
        "title": title,
        "employer": item.get("company"),
        "description": item.get("description"),
        "body": raw.get("text") or "",
        "published_at": raw.get("published_at"),
        "channel": raw.get("channel_username") or raw.get("channel_title") or "",
        "location": item.get("location"),
        "work_mode": item.get("work_mode") or "unclear",
        "salary": item.get("salary"),
        "url": raw.get("url") or "",
    }


def _strip_json_code_fence(text: str) -> str:
    """Remove surrounding JSON markdown code fences if added by the model."""
    if "<think>" in text:
        close = text.find("</think>")
        text = text[close + 8 :].strip() if close >= 0 else text[text.find("{") :]
    if text.startswith("```json") and text.endswith("```"):
        return text[7:-3].strip()
    if text.startswith("```") and text.endswith("```"):
        return text[3:-3].strip()
    return text
