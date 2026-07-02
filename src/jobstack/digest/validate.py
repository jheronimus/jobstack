"""Digest formatting and constraints validation.

Verifies that the compiled digest fits within Telegram limits and is correctly formed.
"""

from __future__ import annotations

import re
from urllib.parse import urlparse

# Simple regex to check link tags
LINK_RE = re.compile(r"<a href=['\"]([^'\"]+)['\"]>")


class DigestValidationError(ValueError):
    """Raised when digest validation checks fail."""


def validate_digest(messages: list[str]) -> None:
    """Validate that the list of messages complies with all formatting invariants.

    Params:
        messages: List of formatted message strings.

    Raises:
        DigestValidationError: If any validation check fails.
    """
    if not messages:
        raise DigestValidationError("Digest is empty.")

    for i, msg in enumerate(messages):
        # 1. Length check
        if len(msg) > 4096:
            raise DigestValidationError(
                f"Message at index {i} exceeds character limit: {len(msg)} > 4096"
            )

        # 2. Balanced HTML tags check (b, i, a)
        _check_balanced_tags(msg, i)

        # 3. URL clickable check
        for match in LINK_RE.finditer(msg):
            url = match.group(1)
            parsed = urlparse(url)
            if not parsed.scheme or not parsed.netloc:
                raise DigestValidationError(
                    f"Message at index {i} contains invalid/non-clickable URL: {url}"
                )


def _check_balanced_tags(msg: str, index: int) -> None:
    """Verify that formatting tags are balanced in the message."""
    tags = [("<b>", "</b>"), ("<i>", "</i>"), ("<a>", "</a>")]
    for open_tag, close_tag in tags:
        # Check 'a' tags separately if they have attributes
        if open_tag == "<a>":
            open_count = len(re.findall(r"<a\b[^>]*>", msg))
        else:
            open_count = msg.count(open_tag)

        close_count = msg.count(close_tag)
        if open_count != close_count:
            raise DigestValidationError(
                f"Message at index {index} has unbalanced HTML tags: "
                f"found {open_count} opening and {close_count} "
                f"closing '{open_tag}' tags."
            )
