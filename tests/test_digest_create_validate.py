"""Tests for digest creation and validation modules."""

from __future__ import annotations

import pytest

from jobstack.digest.create import assemble_digest_messages, create_fallback_digest
from jobstack.digest.validate import DigestValidationError, validate_digest


def test_validate_digest_success() -> None:
    """Test successful validation of a valid digest."""
    messages = [
        "<b>🔥 Рекомендую</b>\n\n"
        "<b>Job Title</b> — <i>Company</i>\n"
        "100k · Remote\n"
        "Почему подходит: matches reasons\n"
        "<a href='http://link.com'>http://link.com</a>"
    ]
    # Should not raise any exception
    validate_digest(messages)


def test_validate_digest_empty() -> None:
    """Test validation failure for empty message list."""
    with pytest.raises(DigestValidationError, match="Digest is empty"):
        validate_digest([])


def test_validate_digest_too_long() -> None:
    """Test validation failure for a message exceeding the character limit."""
    long_msg = "a" * 4097
    with pytest.raises(DigestValidationError, match="exceeds character limit"):
        validate_digest([long_msg])


def test_validate_digest_unbalanced_tags() -> None:
    """Test validation failure for unbalanced HTML tags."""
    invalid_bold = "<b>Bold text"  # missing </b>
    with pytest.raises(DigestValidationError, match="unbalanced HTML tags"):
        validate_digest([invalid_bold])

    invalid_link = "<a href='http://test.com'>Link text"  # missing </a>
    with pytest.raises(DigestValidationError, match="unbalanced HTML tags"):
        validate_digest([invalid_link])


def test_validate_digest_invalid_url() -> None:
    """Test validation failure for non-clickable URLs."""
    invalid_url = "<a href='not_a_valid_url'>Link</a>"
    with pytest.raises(DigestValidationError, match="invalid/non-clickable URL"):
        validate_digest([invalid_url])


def test_assemble_digest_messages_reconstruct() -> None:
    """Test assemble_digest_messages with a list of ads and classifications."""
    ads = [
        {
            "fingerprint": "fp1",
            "title": "React Engineer",
            "employer": "Tech Co",
            "salary": "150k",
            "location": "Berlin",
            "work_mode": "hybrid",
            "url": "http://tech.co/jobs/1",
        }
    ]
    classifications = [
        {"fingerprint": "fp1", "fit": "strong", "reasons": ["react", "location"]}
    ]
    messages = assemble_digest_messages(ads, classifications)
    assert len(messages) == 1
    assert "React Engineer" in messages[0]
    assert "Tech Co" in messages[0]
    assert "react, location" in messages[0]
    assert "http://tech.co/jobs/1" in messages[0]
    validate_digest(messages)


def test_create_fallback_digest() -> None:
    """Test fallback digest generation format."""
    ads = [
        {
            "fingerprint": "fp2",
            "title": "Product Owner",
            "employer": "Sales Co",
            "body": "Leading product owner vacancy details here",
            "url": "http://sales.co/jobs/2",
        }
    ]
    messages = create_fallback_digest(ads)
    assert len(messages) == 1
    assert "Product Owner" in messages[0]
    assert "Оригинальный текст:" in messages[0]
    assert "http://sales.co/jobs/2" in messages[0]
    validate_digest(messages)


def test_strip_json_code_fence_with_thinking() -> None:
    """Test that _strip_json_code_fence removes thinking tags and code fences."""
    from jobstack.digest.classify import _strip_json_code_fence

    raw = '<think>\nSome thinking here...\n</think>\n```json\n{\n  "items": []\n}\n```'
    assert _strip_json_code_fence(raw) == '{\n  "items": []\n}'

    # Test without closing tag
    raw_no_close = '<think>\nSome thinking...\n{\n  "items": []\n}'
    assert _strip_json_code_fence(raw_no_close) == '{\n  "items": []\n}'
