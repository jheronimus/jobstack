"""Filter and classify job ads for the daily digest.

Loads job ads from the database, applies deterministic garbage filters,
and runs the AI classifier on the remainder in a single batch.
"""

from __future__ import annotations

import json
import logging
import re
import sqlite3
from typing import Any

from jobstack.agent.batch import (
    ContextBudget,
    reserve_structured_output,
    run_json_batches,
)
from jobstack.agent.prompt import execute_prompt

logger = logging.getLogger(__name__)

# Character limit for the job description to avoid token limits
_AD_BODY_CHAR_LIMIT = 1200

# Compile safe reject regexes sparingly
_GENERIC_ROUNDUP_RE = re.compile(
    r"(?i)(актуальные вакансии|лучшие вакансии|вакансии в управлении продуктом|"
    r"дайджест вакансий|подборка вакансий)"
)
_NON_JOB_SIGNAL_RE = re.compile(
    r"(?i)(вебинар|эфир|ивент|мероприят|конференция|курс|обучение|инсайт|"
    r"скам|мошенник)"
)
_VACANCY_SIGNAL_RE = re.compile(
    r"(?i)(ваканси|мы ищем|ищем|требуется|обязанности|требования|условия|зарплат|"
    r"резюме|отклик|full.?time|part.?time|remote|удален|гибрид|офис|hh\.ru/vacancy)"
)


async def filter_and_classify_ads(
    ads: list[dict[str, Any]],
    api_key: str,
    base_url: str,
    model: str,
    prompt: str,
    *,
    run_id: int,
    attempt_conn: sqlite3.Connection,
    custom_prompt: str = "",
    budget: ContextBudget | None = None,
) -> list[dict[str, Any]]:
    """
    Load ads from DB, filter out garbage deterministically, and run AI classification.

    Params:
        conn: SQLite connection.
        api_key: API Key for AI service.
        base_url: Endpoint for AI service.
        model: AI model identifier.
        prompt: System prompt for AI classifier.

    Returns:
        List of classification result dictionaries.
    """
    if not ads:
        return []
    passed = [
        p
        for p in ads
        if not is_deterministically_rejected(p.get("title") or "", p.get("body") or "")
    ]
    if not passed:
        return []

    def serialize(batch: list[dict[str, Any]]) -> str:
        jobs = [_normalize_job_for_prompt(job) for job in batch]
        return "Вакансии для классификации:\n" + json.dumps(jobs, ensure_ascii=False)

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
        passed,
        system_prompt=prompt,
        custom_prompt=custom_prompt,
        serialize=serialize,
        reserve_output=reserve_structured_output,
        execute=execute,
        parse=lambda raw, batch: _parse_classification_response(
            raw, [str(job["fingerprint"]) for job in batch]
        ),
        fingerprint=lambda job: str(job["fingerprint"]),
        budget=budget or ContextBudget(),
        run_id=run_id,
        stage="classify",
        attempt_conn=attempt_conn,
    )


def is_deterministically_rejected(title: str, body: str) -> bool:
    """Check text against safe, spare regex patterns to reject obvious non-ads."""
    if not body or not body.strip():
        return True
    if title and _GENERIC_ROUNDUP_RE.search(title):
        return True
    text = f"{title}\n{body}" if title else body
    if _NON_JOB_SIGNAL_RE.search(text) and not _VACANCY_SIGNAL_RE.search(text):
        return True
    return False


def _normalize_job_for_prompt(job: dict[str, Any]) -> dict[str, Any]:
    """Map raw DB ad to prompt JSON model fields."""
    body = job.get("body") or ""
    return {
        "fingerprint": job["fingerprint"],
        "source": job.get("source", "telegram"),
        "title": job.get("title"),
        "company": job.get("employer"),
        "industry": job.get("industry") or "other",
        "description": body[:_AD_BODY_CHAR_LIMIT].strip(),
        "url": job.get("url"),
        "location": job.get("location"),
        "mode": job.get("work_mode") or "unclear",
        "salary": job.get("salary"),
    }


def _parse_classification_response(
    raw_resp: str, expected_fps: list[str]
) -> list[dict[str, Any]]:
    """Parse classification choices text and extract JSON items list."""
    cleaned = _strip_json_code_fence(raw_resp.strip())
    try:
        data = json.loads(cleaned)
    except json.JSONDecodeError as exc:
        raise ValueError(f"Model content not JSON: {exc}. Content: {cleaned}") from exc

    items = data.get("items")
    if not isinstance(items, list):
        raise ValueError("Model response must contain an 'items' list.")

    return _validate_items(items, expected_fps)


def _validate_items(items: list[Any], expected_fps: list[str]) -> list[dict[str, Any]]:
    """Require one structurally valid classification per expected fingerprint."""
    expected = set(expected_fps)
    results: list[dict[str, Any]] = []
    seen: set[str] = set()
    for item in items:
        if not isinstance(item, dict):
            raise ValueError("Each classification item must be an object.")
        fp = item.get("fingerprint")
        if not isinstance(fp, str) or fp not in expected or fp in seen:
            raise ValueError("Classification fingerprints do not match the request.")
        _validate_classification_item(item)
        seen.add(fp)
        results.append(item)
    if seen != expected:
        raise ValueError("Model omitted one or more classification fingerprints.")
    return results


def _validate_classification_item(item: dict[str, Any]) -> None:
    fit = item.get("fit")
    if fit not in {"strong", "moderate", "weak", "reject"}:
        raise ValueError("Classification fit is invalid.")
    score = item.get("score")
    if not isinstance(score, int) or isinstance(score, bool) or not 0 <= score <= 100:
        raise ValueError("Classification score must be an integer from 0 to 100.")
    reasons = item.get("reasons")
    if fit != "reject" and (
        not isinstance(reasons, list)
        or not reasons
        or not all(isinstance(reason, str) and reason.strip() for reason in reasons)
    ):
        raise ValueError("Accepted classifications require factual reasons.")


def _strip_json_code_fence(text: str) -> str:
    """Extract clean JSON by stripping thinking tags and markdown code fences."""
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
