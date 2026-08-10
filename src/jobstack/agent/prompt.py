"""AI agent completions prompting module.

Provides a standard library urllib-based client to send prompts and retrieve
raw text completions from an OpenAI-compatible API gateway, plus a unified
batch runner used by normalization, classification, and repair.
"""

from __future__ import annotations

import asyncio
import json
import logging
import sqlite3
import urllib.error
import urllib.request
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any, TypeVar

from jobstack.agent.batch import ContextBudget, run_json_batches
from jobstack.agent.retry import with_retry

RecordT = TypeVar("RecordT")
ResultT = TypeVar("ResultT")


@dataclass(frozen=True)
class PromptContext:
    """Shared runtime context for one prompt-batch call."""

    api_key: str
    base_url: str
    model: str
    budget: ContextBudget
    run_id: int
    attempt_conn: sqlite3.Connection


async def run_prompt_batch(
    records: list[RecordT],
    *,
    context: PromptContext,
    system_prompt: str,
    custom_prompt: str = "",
    stage: str,
    serialize: Callable[[list[RecordT]], str],
    parse: Callable[[str, list[RecordT]], list[ResultT]],
    reserve_output: Callable[[int], int],
    fingerprint: Callable[[RecordT], str],
) -> list[ResultT]:
    """Run a batched, retried prompt task through one interface.

    Callers supply records and prompt-specific serialize/parse logic. The
    context carries the API credentials, budget, and diagnostics connection.
    """

    async def execute(content: str, max_tokens: int) -> str:
        combined_prompt = f"{system_prompt}\n\n{custom_prompt}".strip()
        return await execute_prompt(
            context.api_key,
            context.base_url,
            context.model,
            combined_prompt,
            content,
            timeout=180.0,
            max_tokens=max_tokens,
            json_mode=True,
        )

    return await run_json_batches(
        records,
        system_prompt=system_prompt,
        custom_prompt=custom_prompt,
        serialize=serialize,
        reserve_output=reserve_output,
        execute=execute,
        parse=parse,
        fingerprint=fingerprint,
        budget=context.budget,
        run_id=context.run_id,
        stage=stage,
        attempt_conn=context.attempt_conn,
    )


def strip_json_code_fence(text: str) -> str:
    """Extract clean JSON from model text by stripping think tags,
    markdown code fences, and any surrounding non-JSON content.
    """
    text = text.strip()

    # Strip reasoning think tags
    if "<think>" in text:
        idx = text.find("</think>")
        text = text[idx + 8 :].strip() if idx != -1 else text[text.find("{") :].strip()

    # Remove markdown code block wraps
    for prefix in ("```json", "```"):
        if text.startswith(prefix) and text.endswith("```"):
            text = text[len(prefix) : -3].strip()

    # Locate boundaries of JSON object
    first, last = text.find("{"), text.rfind("}")
    if first != -1 and last != -1 and last > first:
        text = text[first : last + 1].strip()

    return text


logger = logging.getLogger(__name__)


def _ensure_json_directive(
    system_prompt: str, user_content: str, json_mode: bool
) -> str:
    """Append a JSON directive when JSON mode requires the word in the prompt.

    DeepSeek-backed gateways require the literal word "json" to appear in the
    prompt when ``response_format`` json_object is requested, or they reject
    the request with HTTP 400. Inject a directive when the configured prompts
    do not already mention JSON.
    """
    if not json_mode:
        return user_content
    combined = f"{system_prompt}\n{user_content}"
    if "json" not in combined.lower():
        user_content = (
            f"{user_content}\n\n"
            "Всегда отвечай одним валидным JSON-объектом без пояснений."
        )
    return user_content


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
    url = base_url.rstrip("/")
    if url.endswith("/chat/completions"):
        pass
    elif url.endswith("/v1"):
        url = f"{url}/chat/completions"
    else:
        url = f"{url}/v1/chat/completions"
    user_content = _ensure_json_directive(system_prompt, user_content, json_mode)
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
        resp_text = await _post_with_retry(url, payload, api_key, timeout)
    except Exception as exc:
        logger.error("AI gateway completions request failed: %s", exc)
        raise RuntimeError(f"AI completions request failed: {exc}") from exc
    try:
        resp_json = json.loads(resp_text)
        return str(resp_json["choices"][0]["message"]["content"])
    except (json.JSONDecodeError, KeyError, IndexError) as exc:
        raise ValueError(
            f"Failed to parse choices from API response: {exc}. Response: {resp_text}"
        ) from exc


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


async def _post_with_retry(
    url: str, payload: dict[str, Any], api_key: str, timeout: float
) -> str:
    """POST ``url``, retrying transient HTTP and transport errors."""
    return await with_retry(
        lambda: asyncio.to_thread(_post_request, url, payload, api_key, timeout),
        attempts=3,
        base_delay=1.0,
        max_delay=10.0,
        is_retryable=is_transient_http_error,
        label="AI gateway completions request",
    )


def is_transient_http_error(exc: Exception) -> bool:
    """Return True for retryable transport and rate-limit HTTP errors."""
    if isinstance(exc, urllib.error.HTTPError):
        return exc.code in {408, 429, 500, 502, 503, 504}
    return isinstance(exc, (urllib.error.URLError, TimeoutError, OSError))
