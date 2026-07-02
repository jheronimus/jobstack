"""Digest generation and formatting logic.

Extracts classified ads into structured sections matching docs/DIGEST.md.
"""

from __future__ import annotations

import html
from typing import Any

MAX_MESSAGE_CHARACTERS = 4000


def assemble_digest_messages(
    ads: list[dict[str, Any]],
    classifications: list[dict[str, Any]],
) -> list[str]:
    """Assemble sections into one or more Telegram message strings.

    Params:
        ads: List of raw/normalized ad dictionaries from DB.
        classifications: List of classification choices matching ads.

    Returns:
        List of formatted message strings ready to send.
    """
    ad_map = {ad["fingerprint"]: ad for ad in ads}
    s1, s2, s3 = _group_entries_by_fit(classifications, ad_map)
    return _assemble_sections(s1, s2, s3)


def create_fallback_digest(ads: list[dict[str, Any]]) -> list[str]:
    """Generate a guaranteed-valid fallback digest containing all selected ads.

    Params:
        ads: List of raw/normalized ad dictionaries.

    Returns:
        List of formatted fallback message strings.
    """
    s3_entries = [_format_fallback_entry(ad) for ad in ads]
    return _assemble_sections([], [], s3_entries)


def _group_entries_by_fit(
    classifications: list[dict[str, Any]],
    ad_map: dict[str, dict[str, Any]],
) -> tuple[list[str], list[str], list[str]]:
    """Group entries into strong, moderate, and weak/fallback buckets."""
    s1_entries: list[str] = []  # Recommend
    s2_entries: list[str] = []  # Consider
    s3_entries: list[str] = []  # Just in case

    for c in classifications:
        fp = c.get("fingerprint")
        ad = ad_map.get(fp)  # type: ignore[arg-type]
        if not ad:
            continue

        fit = c.get("fit", "reject")
        if fit == "strong":
            s1_entries.append(_format_normal_entry(ad, c))
        elif fit == "moderate":
            s2_entries.append(_format_normal_entry(ad, c))
        elif fit == "weak":
            s3_entries.append(_format_normal_entry(ad, c))
        elif fit == "fallback":
            s3_entries.append(_format_fallback_entry(ad))

    return s1_entries, s2_entries, s3_entries


def _get_meta_line(ad: dict[str, Any]) -> str:
    """Compile meta-information line for an ad."""
    meta_parts = []
    if ad.get("salary"):
        meta_parts.append(html.escape(ad["salary"]))
    if ad.get("location"):
        meta_parts.append(html.escape(ad["location"]))
    if ad.get("work_mode") and ad["work_mode"] != "unclear":
        meta_parts.append(html.escape(ad["work_mode"]))
    return " · ".join(meta_parts)


def _format_normal_entry(ad: dict[str, Any], classif: dict[str, Any]) -> str:
    """Format normal vacancy entry."""
    company = ad.get("employer")
    title_line = f"<b>{html.escape(ad.get('title') or 'Без названия')}</b>"
    if company:
        title_line += f" — <i>{html.escape(company)}</i>"

    meta_line = _get_meta_line(ad)

    reasons = classif.get("reasons", [])
    why_text = ""
    if reasons:
        why_text = f"Почему подходит: {html.escape(', '.join(reasons))}"

    url = ad.get("url") or ""
    link_line = f"<a href='{url}'>{url}</a>" if url else ""

    parts = [title_line]
    if meta_line:
        parts.append(meta_line)
    if why_text:
        parts.append(why_text)
    if link_line:
        parts.append(link_line)

    return "\n".join(parts)


def _format_fallback_entry(ad: dict[str, Any]) -> str:
    """Format fallback entry when LLM classification is absent."""
    title = f"<b>{html.escape(ad.get('title') or 'Без названия')}</b>"
    body = ad.get("body") or ""
    excerpt = body[:200] + "..." if len(body) > 200 else body
    original_text = f"Оригинальный текст: {html.escape(excerpt)}"
    url = ad.get("url") or ""
    link_line = f"<a href='{url}'>{url}</a>" if url else ""
    return f"{title}\n{original_text}\n{link_line}"


def _append_or_flush(
    current_msg: list[str],
    current_len: int,
    text: str,
    messages: list[str],
    title: str,
) -> tuple[list[str], int]:
    """Append text to message, flushing to messages list if size exceeded."""
    if current_len + len(text) > MAX_MESSAGE_CHARACTERS:
        messages.append("".join(current_msg).strip())
        header_cont = f"<b>🔥 {title} (продолжение)</b>\n\n"
        return [header_cont, text], len(header_cont) + len(text)
    current_msg.append(text)
    return current_msg, current_len + len(text)


def _assemble_sections(s1: list[str], s2: list[str], s3: list[str]) -> list[str]:
    """Assemble sections into one or more Telegram message strings."""
    messages: list[str] = []
    current_msg: list[str] = []
    current_len = 0

    sections = [
        ("Рекомендую", s1),
        ("Можно рассмотреть", s2),
        ("На всякий случай", s3),
    ]

    for title, entries in sections:
        section_header = f"<b>🔥 {title}</b>\n\n"
        if not entries:
            section_header += "Нет подходящих вакансий.\n\n"
            current_msg, current_len = _append_or_flush(
                current_msg, current_len, section_header, messages, title
            )
            continue

        current_msg, current_len = _append_or_flush(
            current_msg, current_len, section_header, messages, title
        )

        for entry in entries:
            entry_text = entry + "\n\n"
            current_msg, current_len = _append_or_flush(
                current_msg, current_len, entry_text, messages, title
            )

    if current_msg:
        messages.append("".join(current_msg).strip())

    return messages
