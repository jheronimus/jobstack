"""Telegram raw post filtering and normalization using LLM.

Uses filter.txt prompt instruction to remove garbage, split multi-job posts,
and output clean normalized ads ready for DB storage.
"""

from __future__ import annotations

import hashlib
import json
import logging
import re
import sqlite3
from datetime import datetime, timezone
from typing import Any

from jobstack.agent.batch import ContextBudget, reserve_structured_output
from jobstack.agent.prompt import (
    PromptContext,
    run_prompt_batch,
    strip_json_code_fence,
)

logger = logging.getLogger(__name__)

_RESUME_RE = re.compile(r"^(?:#)?(?:резюме|cv)\b|^ищу работу\b", re.IGNORECASE)
_QUOTE_RE = re.compile(
    r"^#(?:цитата|цитата_дня|опрос)\b|^цитата дня\b|^опрос\b", re.IGNORECASE
)
_HR_NEWS_RE = re.compile(
    r"#(?:кадровые_перестановки|кадровыеперестановки)\b|"
    r"^#новости\b|^новости hr-рынка\b|"
    r"покидает позицию\b|покинет компанию\b|покидает пост\b|"
    r"назначен на должность\b|назначена на должность\b",
    re.IGNORECASE,
)
_EVENT_START_RE = re.compile(
    r"^(?:бесплатный\s+|бесплатная\s+|онлайн\s*-\s*)?"
    r"(?:вебинар|интенсив|хакатон|курс|дайджест|подкаст|эфир|"
    r"мастер-класс|вебинары|курсы)\b|"
    r"^дайджест\s+прошлых\s+вакансий\b",
    re.IGNORECASE,
)
_NON_JOB_TAGS_RE = re.compile(
    r"#(?:мероприятие|вебинар|курс|курсы|анонс|новости|дайджест|"
    r"подкаст|цитата|цитата_дня|статья|статьи|опрос)\b",
    re.IGNORECASE,
)


def should_drop_raw_post(text: str) -> tuple[bool, str | None]:
    """Apply safe heuristic pre-filter rules to raw Telegram text."""
    stripped = text.strip()
    if len(stripped) < 30:
        return True, "too_short"

    low = stripped.lower()
    first_100 = low[:100]

    if _RESUME_RE.search(low):
        return True, "resume"
    if _QUOTE_RE.search(low):
        return True, "quote_poll"
    if _HR_NEWS_RE.search(low):
        return True, "hr_news"
    if _EVENT_START_RE.search(low):
        return True, "event_start"
    if _NON_JOB_TAGS_RE.search(first_100):
        return True, "non_job_tag_start"

    return False, None


def compute_normalised_hash(text: str) -> str:
    """Compute normalized SHA-256 hash for exact-body deduplication."""
    low = text.lower()
    no_urls = re.sub(r"https?://[^\s\)]+", "", low)
    no_ws = "".join(no_urls.split())
    return hashlib.sha256(no_ws.encode("utf-8")).hexdigest()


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
    """Filter out garbage and normalize raw posts using AI."""
    if not posts:
        return []

    posts = _apply_pre_filter(posts)
    if not posts:
        return []

    to_norm, cloned = _exact_body_dedup(posts, attempt_conn)
    if not to_norm:
        return cloned

    prepared = [_prepare_post(post) for post in to_norm]
    context = PromptContext(
        api_key=api_key,
        base_url=base_url,
        model=model,
        budget=budget or ContextBudget(),
        run_id=run_id,
        attempt_conn=attempt_conn,
    )

    def serialize(batch: list[dict[str, Any]]) -> str:
        payload = [item["payload"] for item in batch]
        return "Публикации для нормализации:\n" + json.dumps(
            payload, ensure_ascii=False
        )

    normalized = await run_prompt_batch(
        prepared,
        context=context,
        system_prompt=prompt,
        custom_prompt=custom_prompt,
        stage=stage,
        serialize=serialize,
        parse=_parse_normalization_response,
        reserve_output=reserve_structured_output,
        fingerprint=lambda item: str(item["source_fingerprint"]),
    )

    return normalized + cloned


def _apply_pre_filter(posts: list[dict[str, Any]]) -> list[dict[str, Any]]:
    filtered = []
    dropped = 0
    for post in posts:
        text = post.get("text") or ""
        drop, reason = should_drop_raw_post(text)
        if drop:
            channel = (
                post.get("channel_username")
                or post.get("channel_title")
                or str(post.get("channel_id") or "")
            )
            msg_id = post.get("message_id")
            logger.info(
                "Telegram dropped pre-filter: ch=%s msg=%s reason=%s txt=%r",
                channel,
                msg_id,
                reason,
                text.strip().replace("\n", " ")[:100],
            )
            dropped += 1
            continue
        filtered.append(post)

    if dropped > 0:
        logger.info("Pre-filter dropped %d raw posts", dropped)
    return filtered


def _get_historical_map(cursor: sqlite3.Cursor) -> dict[str, tuple[str, bool]]:
    cursor.execute("SELECT fingerprint, payload_json FROM raw_telegram_posts")
    historical = cursor.fetchall()

    cursor.execute(
        "SELECT DISTINCT source_fingerprint FROM ads WHERE source = 'telegram'"
    )
    ads_source_fps = {row[0] for row in cursor.fetchall()}

    normalised_map = {}
    for fp, payload_json in historical:
        try:
            payload = json.loads(payload_json)
            txt = payload.get("text") or ""
            if txt:
                norm_hash = compute_normalised_hash(txt)
                normalised_map[norm_hash] = (fp, fp in ads_source_fps)
        except json.JSONDecodeError:
            continue
    return normalised_map


def _exact_body_dedup(
    posts: list[dict[str, Any]],
    attempt_conn: sqlite3.Connection,
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    cursor = attempt_conn.cursor()
    normalised_map = _get_historical_map(cursor)

    to_normalize = []
    cloned_ads: list[dict[str, Any]] = []

    for post in posts:
        text = post.get("text") or ""
        norm_hash = compute_normalised_hash(text)
        new_sf = (
            post.get("fingerprint") or hashlib.sha256(text.encode("utf-8")).hexdigest()
        )

        if norm_hash in normalised_map:
            old_sf, has_ads = normalised_map[norm_hash]
            if old_sf != new_sf:
                _handle_duplicate(cursor, old_sf, new_sf, has_ads, post, cloned_ads)
                continue

        to_normalize.append(post)
    return to_normalize, cloned_ads


def _handle_duplicate(
    cursor: sqlite3.Cursor,
    old_sf: str,
    new_sf: str,
    has_ads: bool,
    post: dict[str, Any],
    cloned_ads: list[dict[str, Any]],
) -> None:
    logger.info("Pre-LLM duplicate: new=%s, old=%s", new_sf, old_sf)
    if not has_ads:
        logger.info("Bypassing duplicate new=%s (previously rejected)", new_sf)
        return

    cursor.execute(
        "SELECT * FROM ads WHERE source_fingerprint = ?",
        (old_sf,),
    )
    old_ads = cursor.fetchall()
    now_str = datetime.now(timezone.utc).isoformat()
    for idx, old_ad in enumerate(old_ads):
        cloned_ads.append(_clone_ad(old_ad, new_sf, idx, post, now_str))


def _clone_ad(
    old_ad: sqlite3.Row,
    new_sf: str,
    idx: int,
    post: dict[str, Any],
    now_str: str,
) -> dict[str, Any]:
    ad_dict = dict(old_ad)
    title = ad_dict["title"]
    identity = f"{new_sf}\0{title.casefold()}\0{idx}"
    new_fp = new_sf if idx == 0 else hashlib.sha256(identity.encode()).hexdigest()
    ad_dict["fingerprint"] = new_fp
    ad_dict["source_fingerprint"] = new_sf
    ad_dict["url"] = post.get("url") or ad_dict["url"]
    ad_dict["channel"] = (
        post.get("channel_username") or post.get("channel_title") or ad_dict["channel"]
    )
    ad_dict["published_at"] = post.get("published_at") or ad_dict["published_at"]
    ad_dict["added_at"] = now_str
    ad_dict["updated_at"] = now_str
    return ad_dict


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
            "channel": (
                post.get("channel_username") or post.get("channel_title") or ""
            ),
            "text": text,
            "url": post.get("url") or "",
        },
    }


def _is_salary_empty(val: Any) -> bool:
    if not val:
        return True
    if isinstance(val, dict):
        return not (val.get("from_amount") or val.get("to_amount"))
    if isinstance(val, str):
        try:
            d = json.loads(val)
            return not (d.get("from_amount") or d.get("to_amount"))
        except json.JSONDecodeError:
            pass
    return True


def _is_ad_empty(ad: dict[str, Any]) -> bool:
    """Check if normalized ad contains no meaningful info besides title."""
    return (
        not (ad.get("responsibilities") or "").strip()
        and not (ad.get("employer") or "").strip()
        and not (ad.get("location") or "").strip()
        and (ad.get("work_mode") or "unclear") == "unclear"
        and _is_salary_empty(ad.get("salary"))
    )


def _parse_normalization_response(
    raw_resp: str, prepared: list[dict[str, Any]]
) -> list[dict[str, Any]]:
    cleaned = strip_json_code_fence(raw_resp)
    items = json.loads(cleaned).get("items")
    if not isinstance(items, list):
        raise ValueError("Model response must contain an items list.")
    sources = {str(item["source_fingerprint"]): item["raw"] for item in prepared}
    indexes: dict[str, int] = {}
    normalized: list[dict[str, Any]] = []
    for item in items:
        if not isinstance(item, dict):
            raise ValueError("Each normalized item must be an object.")
        source_fp = str(item.get("source_fingerprint"))
        if source_fp not in sources:
            raise ValueError("Normalized item has an unknown fingerprint.")
        title = item.get("title")
        if not isinstance(title, str) or not title.strip():
            raise ValueError("Normalized item has no job-position title.")
        idx = indexes.get(source_fp, 0)
        indexes[source_fp] = idx + 1
        grounded = _ground_item(item, sources[source_fp], source_fp, idx)
        if _is_ad_empty(grounded):
            logger.info("Dropping empty normalized ad: title=%r", title)
            continue
        normalized.append(grounded)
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
        "employer": item.get("company") or item.get("employer"),
        "responsibilities": item.get("responsibilities") or item.get("description"),
        "body": raw.get("text") or "",
        "published_at": raw.get("published_at"),
        "channel": raw.get("channel_username") or raw.get("channel_title") or "",
        "location": item.get("location"),
        "work_mode": item.get("work_mode") or "unclear",
        "salary": item.get("salary"),
        "url": raw.get("url") or "",
    }
