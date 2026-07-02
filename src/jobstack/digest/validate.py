"""Validation and bounded repair for digest entries and Telegram HTML."""

from __future__ import annotations

import re
from collections.abc import Awaitable, Callable
from typing import Any
from urllib.parse import urlparse

_URL_RE = re.compile(r"https?://[^\s<>()]+")
_TAG_RE = re.compile(r"<[^>]+>")
_LINK_RE = re.compile(r"<a href=(['\"])(.*?)\1>")
_MARKDOWN_RE = re.compile(r"(?:\*\*|__|~~|`)")
_PLACEHOLDERS = {"без названия", "неизвестно", "unknown", "n/a", "none", "null"}


class DigestValidationError(ValueError):
    """Raised when compiled output cannot be safely delivered."""


def validate_ad(ad: dict[str, Any]) -> list[str]:
    """Return malformed required field names in deterministic order."""
    errors: list[str] = []
    if not _valid_required_text(ad.get("title")):
        errors.append("title")
    if not _valid_required_text(ad.get("employer")):
        errors.append("employer")
    if not _valid_url(ad.get("url")):
        errors.append("url")
    return errors


def _valid_required_text(value: object) -> bool:
    if not isinstance(value, str) or not value.strip():
        return False
    text = value.strip()
    return text.casefold() not in _PLACEHOLDERS and _MARKDOWN_RE.search(text) is None


def _valid_url(value: object) -> bool:
    if not isinstance(value, str):
        return False
    parsed = urlparse(value)
    return parsed.scheme in {"http", "https"} and bool(parsed.netloc)


def extract_url_candidates(text: str) -> list[str]:
    """Extract unique HTTP URLs without requesting them."""
    candidates = [match.rstrip(".,;:!?") for match in _URL_RE.findall(text)]
    valid = (candidate for candidate in candidates if _valid_url(candidate))
    return list(dict.fromkeys(valid))


async def repair_ad(
    ad: dict[str, Any],
    raw_post: dict[str, object],
    normalize: Callable[[dict[str, object]], Awaitable[list[dict[str, Any]]]],
) -> tuple[dict[str, Any] | None, list[str]]:
    """Normalize one malformed ad once while preserving source-owned identity."""
    invalid_before = validate_ad(ad)
    normalized = await normalize(raw_post)
    if not normalized:
        return None, []
    candidate = {**ad, **normalized[0]}
    candidate["fingerprint"] = ad.get("fingerprint")
    candidate["source_fingerprint"] = ad.get("source_fingerprint")
    canonical = ad.get("url") or raw_post.get("url")
    allowed = extract_url_candidates(str(raw_post.get("text") or ""))
    proposed = candidate.get("url")
    if _valid_url(canonical):
        candidate["url"] = canonical
    elif proposed not in allowed:
        candidate["url"] = None
    if validate_ad(candidate):
        return None, []
    invalid_after = validate_ad(candidate)
    repaired = [field for field in invalid_before if field not in invalid_after]
    return candidate, repaired


def validate_digest(message: str) -> None:
    """Validate one Telegram HTML message and its hard delivery limit."""
    if not message:
        raise DigestValidationError("Digest is empty.")
    if len(message) > 4096:
        raise DigestValidationError("Digest exceeds the 4096-character limit.")
    _validate_tags(message)
    _validate_balanced_tags(message)
    _validate_links(message)


def _validate_tags(message: str) -> None:
    for tag in _TAG_RE.findall(message):
        if not _supported_tag(tag):
            raise DigestValidationError(f"Digest contains unsupported HTML tag: {tag}")


def _validate_balanced_tags(message: str) -> None:
    for name in ("b", "i", "a"):
        opening = len(re.findall(rf"<{name}(?:\s[^>]*)?>", message))
        closing = message.count(f"</{name}>")
        if opening != closing:
            raise DigestValidationError(f"Digest contains unbalanced {name} tags.")


def _validate_links(message: str) -> None:
    for match in _LINK_RE.finditer(message):
        if not _valid_url(match.group(2)):
            raise DigestValidationError("Digest contains an invalid URL.")


def _supported_tag(tag: str) -> bool:
    if tag in {"<b>", "</b>", "<i>", "</i>", "</a>"}:
        return True
    return _LINK_RE.fullmatch(tag) is not None
