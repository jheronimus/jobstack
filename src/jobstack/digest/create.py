"""Ranked single-message digest rendering for Telegram HTML."""

from __future__ import annotations

import html
import json
from typing import Any

from jobstack.digest.validate import validate_ad

MAX_MESSAGE_CHARACTERS = 4096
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
        entry = _format_entry(ad, classification)
        accepted[fit].append(entry)
        candidate = _render_sections(accepted)
        if len(candidate) <= MAX_MESSAGE_CHARACTERS:
            continue
        accepted[fit].pop()
        omitted.append(fingerprint)
    return _render_sections(accepted), omitted


def _format_entry(ad: dict[str, Any], classification: dict[str, Any]) -> str:
    title = html.escape(str(ad["title"]))
    employer = html.escape(str(ad["employer"]))
    headline = f"<b>{title}</b> in <i>{employer}</i>"
    optional = _optional_metadata(ad)
    if optional:
        headline += ", " + ", ".join(optional)
    reasons = classification.get("reasons") or []
    reason_line = "; ".join(
        (
            str(reason)
            .replace("**", "")
            .replace("__", "")
            .replace("~~", "")
            .replace("`", "")
        )
        for reason in reasons
    )

    responsibilities = ad.get("responsibilities") or (ad.get("body") or "")[:500]
    resp_text = ""
    if responsibilities and responsibilities.strip():
        resp_text = f"\n\n{html.escape(responsibilities.strip())}"

    url = html.escape(str(ad["url"]), quote=True)
    return (
        f"{headline}{resp_text}\n\n<b>Почему:</b> {html.escape(reason_line)}\n"
        f'<a href="{url}">Открыть вакансию</a>'
    )


def _optional_metadata(ad: dict[str, Any]) -> list[str]:
    values: list[str] = []
    mode = ad.get("work_mode")
    if isinstance(mode, str) and mode and mode != "unclear":
        values.append(html.escape(mode))
    salary = _format_salary(ad.get("salary"))
    if salary:
        values.append(html.escape(salary))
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
