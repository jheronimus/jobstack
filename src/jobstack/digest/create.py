"""Ranked single-message digest rendering for Telegram HTML."""

from __future__ import annotations

import html
import json
import re
from typing import Any

from jobstack.digest.validate import validate_ad

MAX_MESSAGE_CHARACTERS = 4096
_MARKDOWN_EMPHASIS = ("**", "__", "~~", "`")
_MARKDOWN_LINK_RE = re.compile(r"\[([^\]]*)\]\([^)]*\)")
_SENTENCE_BOUNDARY_RE = re.compile(r"(?<=[.!?])\s+")
_LEADING_BULLET_RE = re.compile(r"^[\s\-•*·–—]+")
_ABBREVIATION_END_RE = re.compile(
    r"(?:т\.д|т\.п|т\.е|г|руб|др|проч|см|напр|обл|ул)\.$",
    re.IGNORECASE,
)
_MAX_RESPONSIBILITY_ITEMS = 8
_MAX_RESPONSIBILITY_ITEM_CHARS = 160
_SECTIONS = (
    ("strong", "Рекомендую"),
    ("moderate", "Можно рассмотреть"),
    ("weak", "На всякий случай"),
)


def assemble_digest(
    ads: list[dict[str, Any]], classifications: list[dict[str, Any]]
) -> tuple[str, list[str]]:
    """Return one ranked message and fingerprints omitted by the size limit."""
    ad_map = {str(ad["fingerprint"]): ad for ad in ads}
    split_sources = _split_source_fingerprints(ads)
    ranked = sorted(
        classifications,
        key=lambda item: (
            {"strong": 0, "moderate": 1, "weak": 2}.get(str(item.get("fit")), 3),
            -int(item.get("score") or 0),
        ),
    )
    accepted: dict[str, list[str]] = {fit: [] for fit, _ in _SECTIONS}
    omitted: list[str] = []
    for classification in ranked:
        fit = str(classification.get("fit"))
        fingerprint = str(classification.get("fingerprint") or "")
        ad = ad_map.get(fingerprint)
        if fit not in accepted or ad is None or validate_ad(ad):
            continue
        entry = _format_entry(
            ad,
            classification,
            allow_body_fallback=str(ad.get("source_fingerprint")) not in split_sources,
        )
        accepted[fit].append(entry)
        candidate = _render_sections(accepted)
        if len(candidate) <= MAX_MESSAGE_CHARACTERS:
            continue
        accepted[fit].pop()
        omitted.append(fingerprint)
    return _render_sections(accepted), omitted


def _format_entry(
    ad: dict[str, Any],
    classification: dict[str, Any],
    *,
    allow_body_fallback: bool = True,
) -> str:
    title = html.escape(str(ad["title"]), quote=False)
    employer = html.escape(str(ad["employer"]), quote=False)
    headline = f"<b>{title}</b> in <i>{employer}</i>"
    optional = _optional_metadata(ad)
    if optional:
        headline += ", " + ", ".join(optional)
    reasons = classification.get("reasons") or []
    reason_line = "; ".join(_strip_markdown(str(reason)) for reason in reasons)

    raw_responsibilities = (ad.get("responsibilities") or "").strip()
    if not raw_responsibilities and allow_body_fallback:
        raw_responsibilities = (ad.get("body") or "").strip()[:500]
    resp_text = _format_responsibilities(raw_responsibilities)
    if resp_text:
        resp_text = f"\n\n{resp_text}"

    url = html.escape(str(ad["url"]), quote=True)
    reasons_html = html.escape(reason_line, quote=False)
    return (
        f"{headline}{resp_text}\n\n<b>Почему:</b> {reasons_html}\n"
        f'<a href="{url}">Открыть вакансию</a>'
    )


def _format_responsibilities(text: str) -> str:
    """Render responsibilities text as a dash-bulleted HTML-safe list."""
    items = _split_responsibility_items(text)
    if not items:
        return ""
    escaped = [html.escape(item, quote=False) for item in items]
    return "\n".join(f"- {item}" for item in escaped)


def _split_responsibility_items(text: str) -> list[str]:
    """Split responsibilities into clean, deduplicated bullet items."""
    text = _strip_markdown(text).strip()
    items: list[str] = []
    for chunk in re.split(r"[;\n]+", text):
        item = _LEADING_BULLET_RE.sub("", chunk).strip()
        if not item:
            continue
        items.extend(_split_long_prose(item))
    deduped: list[str] = []
    seen: set[str] = set()
    for item in items:
        key = item.casefold()
        if key not in seen:
            seen.add(key)
            deduped.append(item)
    return deduped[:_MAX_RESPONSIBILITY_ITEMS]


def _split_long_prose(text: str) -> list[str]:
    """Split one long prose chunk into sentence bullets, guarding abbreviations."""
    if len(text) <= _MAX_RESPONSIBILITY_ITEM_CHARS:
        return [text]
    parts: list[str] = []
    last = 0
    for match in _SENTENCE_BOUNDARY_RE.finditer(text):
        sentence = text[last : match.end()].strip()
        if sentence and not _ABBREVIATION_END_RE.search(sentence):
            parts.append(sentence)
            last = match.end()
    tail = text[last:].strip()
    if tail:
        parts.append(tail)
    return [part for part in parts if part] or [text]


def _split_source_fingerprints(ads: list[dict[str, Any]]) -> set[str]:
    """Return source fingerprints that produced more than one ad (multi-job post)."""
    counts: dict[str, int] = {}
    for ad in ads:
        fp = str(ad.get("source_fingerprint") or "")
        if fp:
            counts[fp] = counts.get(fp, 0) + 1
    return {fp for fp, count in counts.items() if count > 1}


def _strip_markdown(text: str) -> str:
    """Drop Markdown emphasis and inline-link syntax Telegram HTML cannot render."""
    text = _MARKDOWN_LINK_RE.sub(r"\1", text)
    for marker in _MARKDOWN_EMPHASIS:
        text = text.replace(marker, "")
    return text


def _optional_metadata(ad: dict[str, Any]) -> list[str]:
    values: list[str] = []
    mode = ad.get("work_mode")
    if isinstance(mode, str) and mode and mode != "unclear":
        values.append(html.escape(mode, quote=False))
    salary = _format_salary(ad.get("salary"))
    if salary:
        values.append(html.escape(salary, quote=False))
    return values


def _format_salary(value: object) -> str:
    if not isinstance(value, str):
        return ""
    try:
        parsed = json.loads(value)
    except json.JSONDecodeError:
        return value
    if not isinstance(parsed, dict):
        return value
    lower = parsed.get("from_amount") or parsed.get("from")
    upper = parsed.get("to_amount") or parsed.get("to")
    currency = parsed.get("currency") or ""
    amount = "–".join(str(part) for part in (lower, upper) if part is not None)
    return " ".join(part for part in (amount, str(currency)) if part)


def _render_sections(entries: dict[str, list[str]]) -> str:
    parts: list[str] = []
    for fit, title in _SECTIONS:
        parts.append(f"<b>🔥 {title}</b>")
        section_entries = entries[fit]
        body = "\n\n".join(section_entries)
        parts.append(body if body else "Нет подходящих вакансий.")
    return "\n\n".join(parts)
