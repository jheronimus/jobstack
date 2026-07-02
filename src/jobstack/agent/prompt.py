"""AI agent completions prompting module.

Provides a standard library urllib-based client to send prompts and retrieve
raw text completions from an OpenAI-compatible API gateway.
"""

from __future__ import annotations

import asyncio
import json
import logging
import urllib.error
import urllib.request
from typing import Any

logger = logging.getLogger(__name__)


async def execute_prompt(
    api_key: str,
    base_url: str,
    model: str,
    system_prompt: str,
    user_content: str,
    timeout: float = 60.0,
    max_tokens: int | None = None,
    json_mode: bool = False,
) -> str:
    """
    Send prompt messages to the API gateway and retrieve the completions response.

    Params:
        api_key: API authorization key.
        base_url: Endpoint base URL.
        model: Model name.
        system_prompt: System context instruction.
        user_content: User payload prompt content.
        timeout: Network request timeout.

    Returns:
        Completions response content as raw string.
    """
    url = _get_completions_url(base_url)
    payload = {
        "model": model,
        "messages": [
            {"role": "system", "content": system_prompt},
            {"role": "user", "content": user_content},
        ],
        "temperature": 0.0,
    }
    if max_tokens is not None:
        payload["max_tokens"] = max_tokens
    if json_mode:
        payload["response_format"] = {"type": "json_object"}
    try:
        resp_text = await asyncio.to_thread(
            _post_request, url, payload, api_key, timeout
        )
    except Exception as exc:
        logger.error("AI gateway completions request failed: %s", exc)
        raise RuntimeError(f"AI completions request failed: {exc}") from exc
    return _parse_response_content(resp_text)


def _get_completions_url(base_url: str) -> str:
    """Format and normalize the API base URL to completions endpoint."""
    url = base_url.rstrip("/")
    if url.endswith("/chat/completions"):
        return url
    if url.endswith("/v1"):
        return f"{url}/chat/completions"
    return f"{url}/v1/chat/completions"


def _post_request(
    url: str, payload: dict[str, Any], api_key: str, timeout: float
) -> str:
    """Perform synchronous HTTP POST request using standard library urllib."""
    data = json.dumps(payload).encode("utf-8")
    req = urllib.request.Request(
        url,
        data=data,
        headers={
            "Authorization": f"Bearer {api_key}",
            "Content-Type": "application/json",
            "User-Agent": "jobstack-python/1.0",
        },
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=timeout) as response:
        return response.read().decode("utf-8")


def _parse_response_content(resp_text: str) -> str:
    """Parse OpenAI compatible API response json and extract message content."""
    try:
        resp_json = json.loads(resp_text)
        return str(resp_json["choices"][0]["message"]["content"])
    except (json.JSONDecodeError, KeyError, IndexError) as exc:
        raise ValueError(
            f"Failed to parse choices from API response: {exc}. Response: {resp_text}"
        ) from exc
