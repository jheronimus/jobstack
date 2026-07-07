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

from jobstack.agent.batch import ContextBudget, reserve_structured_output
from jobstack.agent.prompt import PromptContext, run_prompt_batch, strip_json_code_fence

logger = logging.getLogger(__name__)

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


def normalise_company_title(company: str | None, title: str | None) -> str | None:
    """Normalize company and title for duplicate detection."""
    if not company or not company.strip() or not title or not title.strip():
        return None
    c_clean = re.sub(r"[^a-zA-Z0-9а-яА-ЯёЁ]", "", company.lower())
    t_clean = re.sub(r"[^a-zA-Z0-9а-яА-ЯёЁ]", "", title.lower())
    if not c_clean or not t_clean:
        return None
    return f"{c_clean}\0{t_clean}"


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

    passed = _post_llm_dedup(passed, attempt_conn)
    if not passed:
        return []

    context = PromptContext(
        api_key=api_key,
        base_url=base_url,
        model=model,
        budget=budget or ContextBudget(),
        run_id=run_id,
        attempt_conn=attempt_conn,
    )

    def serialize(batch: list[dict[str, Any]]) -> str:
        jobs = [_normalize_job_for_prompt(job) for job in batch]
        return "Вакансии для классификации:\n" + json.dumps(jobs, ensure_ascii=False)

    return await run_prompt_batch(
        passed,
        context=context,
        system_prompt=prompt,
        custom_prompt=custom_prompt,
        stage="classify",
        serialize=serialize,
        parse=lambda raw, batch: _parse_classification_response(
            raw, [str(job["fingerprint"]) for job in batch]
        ),
        reserve_output=reserve_structured_output,
        fingerprint=lambda job: str(job["fingerprint"]),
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


def _load_db_ads_last_14_days(attempt_conn: sqlite3.Connection) -> list[dict[str, Any]]:
    cursor = attempt_conn.cursor()
    cursor.execute(
        "SELECT fingerprint, employer, title, published_at, added_at, url "
        "FROM ads WHERE added_at > datetime('now', '-14 days')"
    )
    return [dict(row) for row in cursor.fetchall()]


def _group_ads_by_company_title(
    all_ads: list[dict[str, Any]],
) -> dict[str, list[dict[str, Any]]]:
    groups: dict[str, list[dict[str, Any]]] = {}
    for ad in all_ads:
        emp = ad.get("employer") or ad.get("company")
        key = normalise_company_title(emp, ad.get("title"))
        if key:
            groups.setdefault(key, []).append(ad)
    return groups


def _post_llm_dedup(
    passed: list[dict[str, Any]], attempt_conn: sqlite3.Connection
) -> list[dict[str, Any]]:
    db_ads = _load_db_ads_last_14_days(attempt_conn)
    pending_fps = {str(p["fingerprint"]) for p in passed}
    all_ads_map = {str(ad["fingerprint"]): ad for ad in db_ads}
    for p in passed:
        fp = str(p["fingerprint"])
        if fp not in all_ads_map:
            all_ads_map[fp] = p

    groups = _group_ads_by_company_title(list(all_ads_map.values()))
    to_drop = set()
    for key, ad_list in groups.items():
        if len(ad_list) <= 1:
            continue

        ad_list.sort(key=lambda x: x.get("published_at") or x.get("added_at") or "")
        oldest_fp = str(ad_list[0]["fingerprint"])

        for other in ad_list[1:]:
            other_fp = str(other["fingerprint"])
            if other_fp in pending_fps:
                to_drop.add(other_fp)
                logger.info(
                    "Post-LLM duplicate dropped: fp=%s oldest=%s key=%r",
                    other_fp,
                    oldest_fp,
                    key,
                )

    return [p for p in passed if str(p["fingerprint"]) not in to_drop]


def _normalize_job_for_prompt(job: dict[str, Any]) -> dict[str, Any]:
    """Map raw DB ad to prompt JSON model fields."""
    resp = job.get("responsibilities") or (job.get("body") or "")[:500]
    return {
        "fingerprint": job["fingerprint"],
        "source": job.get("source", "telegram"),
        "title": job.get("title"),
        "company": job.get("employer"),
        "industry": job.get("industry") or "other",
        "responsibilities": resp.strip(),
        "url": job.get("url"),
        "location": job.get("location"),
        "mode": job.get("work_mode") or "unclear",
        "salary": job.get("salary"),
    }


def _parse_classification_response(
    raw_resp: str, expected_fps: list[str]
) -> list[dict[str, Any]]:
    """Parse classification choices text and extract JSON items list."""
    cleaned = strip_json_code_fence(raw_resp)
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
