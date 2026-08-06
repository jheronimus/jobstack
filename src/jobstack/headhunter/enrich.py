"""LLM-based responsibilities enrichment for Headhunter vacancies.

Headhunter vacancies arrive with a full ``description`` but no extracted
``responsibilities`` field. This module runs them through the shared normalize
prompt (the same one used for Telegram posts) in batches and merges the
extracted bullet responsibilities back into the vacancy dicts before they are
persisted as ads.
"""

from __future__ import annotations

import hashlib
import json
import logging
import sqlite3
from typing import Any

from jobstack.agent.batch import ContextBudget, reserve_structured_output
from jobstack.agent.prompt import (
    PromptContext,
    run_prompt_batch,
    strip_json_code_fence,
)
from jobstack.headhunter.store import strip_html

logger = logging.getLogger(__name__)


async def enrich_hh_responsibilities(
    vacancies: list[dict[str, Any]],
    api_key: str,
    base_url: str,
    model: str,
    prompt: str,
    *,
    run_id: int,
    attempt_conn: sqlite3.Connection,
    budget: ContextBudget,
) -> list[dict[str, Any]]:
    """Return vacancies with ``responsibilities`` populated via the LLM.

    Vacancies that already carry a responsibilities value are passed through
    unchanged. Extraction is best-effort: vacancies the model cannot process
    keep their original dict and fall back to body text in the digest.

    Params:
        vacancies: Raw Headhunter job dicts with a ``description`` field.
        api_key: API key for the AI service.
        base_url: Endpoint for the AI service.
        model: AI model identifier.
        prompt: Normalize system prompt (``global_settings.filter_prompt``).
        run_id: Current HH collection run id for diagnostics.
        attempt_conn: SQLite connection for AI attempt diagnostics.
        budget: Context budget for batching.

    Returns:
        Vacancy dicts, with ``responsibilities`` merged in where extracted.
    """
    pending = [v for v in vacancies if not (v.get("responsibilities") or "").strip()]
    if not pending:
        return vacancies
    prepared = [_prepare_vacancy(vacancy) for vacancy in pending]

    context = PromptContext(
        api_key=api_key,
        base_url=base_url,
        model=model,
        budget=budget,
        run_id=run_id,
        attempt_conn=attempt_conn,
    )

    def serialize(batch: list[dict[str, Any]]) -> str:
        payload = [item["payload"] for item in batch]
        return "Вакансии для нормализации:\n" + json.dumps(payload, ensure_ascii=False)

    results = await run_prompt_batch(
        prepared,
        context=context,
        system_prompt=prompt,
        stage="hh_responsibilities",
        serialize=serialize,
        parse=_parse_responsibilities_response,
        reserve_output=reserve_structured_output,
        fingerprint=lambda item: str(item["fingerprint"]),
    )
    responsibilities = dict(results)

    enriched: list[dict[str, Any]] = []
    for vacancy in vacancies:
        vid = str(vacancy.get("_vacancy_id") or "")
        if vid in responsibilities:
            vacancy = {**vacancy, "responsibilities": responsibilities[vid]}
        enriched.append(vacancy)
    logger.info(
        "HH responsibilities: %d/%d vacancies enriched",
        len(responsibilities),
        len(vacancies),
    )
    return enriched


def _prepare_vacancy(vacancy: dict[str, Any]) -> dict[str, Any]:
    vid = str(vacancy.get("_vacancy_id") or "")
    text = strip_html(vacancy.get("description") or "")
    fingerprint = hashlib.sha256(f"{vid}|{text[:256]}".encode()).hexdigest()
    return {
        "fingerprint": fingerprint,
        "source_fingerprint": vid,
        "payload": {
            "source_fingerprint": vid,
            "title": vacancy.get("title") or vacancy.get("name") or "",
            "text": text,
            "url": vacancy.get("_url") or f"https://hh.ru/vacancy/{vid}",
        },
    }


def _parse_responsibilities_response(
    raw_resp: str, prepared: list[dict[str, Any]]
) -> list[tuple[str, str]]:
    cleaned = strip_json_code_fence(raw_resp)
    items = json.loads(cleaned).get("items")
    if not isinstance(items, list):
        raise ValueError("Model response must contain an items list.")
    known = {str(item["source_fingerprint"]) for item in prepared}
    result: list[tuple[str, str]] = []
    for item in items:
        if not isinstance(item, dict):
            continue
        vid = str(item.get("source_fingerprint") or "")
        responsibilities = (item.get("responsibilities") or "").strip()
        if vid in known and responsibilities:
            result.append((vid, responsibilities))
    return result
