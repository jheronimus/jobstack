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
    conn: sqlite3.Connection,
    api_key: str,
    base_url: str,
    model: str,
    prompt: str,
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
    ads = _load_ads_from_db(conn)
    if not ads:
        return []
    passed = [
        p
        for p in ads
        if not is_deterministically_rejected(p.get("title") or "", p.get("body") or "")
    ]
    if not passed:
        return []

    # Chunk passed ads into batches of 5 to avoid timeouts
    batch_size = 5
    results: list[dict[str, Any]] = []

    for i in range(0, len(passed), batch_size):
        chunk = passed[i : i + batch_size]
        input_jobs = [_normalize_job_for_prompt(j) for j in chunk]
        jobs_json = json.dumps(input_jobs, ensure_ascii=False)
        user_content = f"Vacancies to classify:\n{jobs_json}"
        try:
            raw_resp = await execute_prompt(
                api_key,
                base_url,
                model,
                prompt,
                user_content,
                timeout=180.0,
            )
            parsed_chunk = _parse_classification_response(
                raw_resp, [j["fingerprint"] for j in chunk]
            )
            results.extend(parsed_chunk)
        except Exception as exc:
            logger.error("AI classification batch execution failed: %s", exc)
            raise

    return results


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


def _load_ads_from_db(conn: sqlite3.Connection) -> list[dict[str, Any]]:
    """Load all stored ads from the database."""
    cursor = conn.cursor()
    cursor.execute("SELECT * FROM ads;")
    rows = cursor.fetchall()
    return [dict(row) for row in rows]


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

    return _align_and_fill_items(items, expected_fps)


def _align_and_fill_items(
    items: list[Any], expected_fps: list[str]
) -> list[dict[str, Any]]:
    """Map model results back to expected fingerprints, filling defaults for missing."""
    expected = set(expected_fps)
    results = []
    seen = set()
    for item in items:
        if not isinstance(item, dict):
            continue
        fp = item.get("fingerprint")
        if fp in expected and fp not in seen:
            seen.add(fp)
            results.append(item)

    missing = expected - seen
    if missing:
        logger.warning("Model classification omitted fingerprints: %s", missing)
        for fp in missing:
            results.append(
                {
                    "fingerprint": fp,
                    "fit": "reject",
                    "track": "other",
                    "score": 0,
                    "reasons": ["omitted by model"],
                    "risks": ["omitted by model"],
                    "industry": "other",
                }
            )
    return results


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
