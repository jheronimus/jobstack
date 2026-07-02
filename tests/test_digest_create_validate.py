"""Tests for digest entry repair, rendering, and Telegram validation."""

from __future__ import annotations

import asyncio

import pytest

from jobstack.digest.create import assemble_digest
from jobstack.digest.validate import (
    DigestValidationError,
    extract_url_candidates,
    repair_ad,
    validate_ad,
    validate_digest,
)


def _ad(fp: str, title: str = "Product Manager") -> dict[str, object]:
    return {
        "fingerprint": fp,
        "source_fingerprint": f"source-{fp}",
        "title": title,
        "employer": "Acme",
        "body": "Ищем Product Manager в Acme",
        "work_mode": "remote",
        "salary": "200 000 ₽",
        "url": f"https://t.me/jobs/{fp}",
    }


def test_validate_ad_rejects_malformed_required_fields_and_url() -> None:
    ad = _ad("1", "**Без названия**")
    ad["employer"] = ""
    ad["url"] = "javascript:alert(1)"

    errors = validate_ad(ad)

    assert errors == ["title", "employer", "url"]


def test_extract_url_candidates_is_bounded_to_source_text() -> None:
    text = "Отклик: https://example.com/jobs/1 и https://t.me/hr/2."

    assert extract_url_candidates(text) == [
        "https://example.com/jobs/1",
        "https://t.me/hr/2",
    ]


def test_repair_ad_preserves_identity_and_canonical_url() -> None:
    ad = _ad("1", "**Product**")
    ad["employer"] = None
    raw: dict[str, object] = {
        "text": str(ad["body"]),
        "url": str(ad["url"]),
    }

    async def normalize(_raw: dict[str, object]) -> list[dict[str, object]]:
        repaired = _ad("invented", "Product Manager")
        repaired["url"] = "https://invented.invalid/job"
        return [repaired]

    repaired, fields = asyncio.run(repair_ad(ad, raw, normalize))

    assert repaired is not None
    assert repaired["fingerprint"] == "1"
    assert repaired["url"] == "https://t.me/jobs/1"
    assert fields == ["title", "employer"]


def test_repair_ad_omits_still_invalid_result() -> None:
    ad = _ad("1", "**Product**")

    async def normalize(_raw: dict[str, object]) -> list[dict[str, object]]:
        return [{**ad, "title": "Без названия"}]

    repaired, fields = asyncio.run(repair_ad(ad, {"text": "raw"}, normalize))

    assert repaired is None
    assert fields == []


def test_assemble_digest_uses_agreed_format_and_score_order() -> None:
    ads = [_ad("low", "Lower"), _ad("high", "Higher")]
    classifications = [
        {
            "fingerprint": "low",
            "fit": "strong",
            "score": 90,
            "reasons": ["Подходит по роли"],
        },
        {
            "fingerprint": "high",
            "fit": "strong",
            "score": 99,
            "reasons": ["Подходит по продукту"],
        },
    ]

    message, omitted = assemble_digest(ads, classifications)

    assert omitted == []
    assert message.index("Higher") < message.index("Lower")
    assert "<b>Higher</b> in <i>Acme</i>, remote, 200 000 ₽" in message
    assert "Почему подходит" not in message
    assert "Оригинальный текст" not in message
    assert "Без названия" not in message
    assert message.count("🔥 Рекомендую") == 1
    assert message.count("🔥 Можно рассмотреть") == 1
    assert message.count("🔥 На всякий случай") == 1
    validate_digest(message)


def test_assemble_digest_omits_optional_punctuation() -> None:
    ad = _ad("1")
    ad["work_mode"] = "unclear"
    ad["salary"] = None
    message, _ = assemble_digest(
        [ad],
        [
            {
                "fingerprint": "1",
                "fit": "moderate",
                "score": 75,
                "reasons": ["Смежная роль"],
            }
        ],
    )

    assert "<b>Product Manager</b> in <i>Acme</i>\n\n" in message
    assert "Acme</i>," not in message


def test_assemble_digest_returns_one_bounded_message() -> None:
    ads = [_ad(str(index), f"Role {index}") for index in range(30)]
    classifications = [
        {
            "fingerprint": str(index),
            "fit": "weak",
            "score": 69 - index,
            "reasons": ["Причина " + "x" * 300],
        }
        for index in range(30)
    ]

    message, omitted = assemble_digest(ads, classifications)

    assert len(message) <= 4096
    assert omitted
    assert "Role 0" in message
    assert "Role 29" not in message
    validate_digest(message)


def test_validate_digest_rejects_unsupported_or_invalid_html() -> None:
    with pytest.raises(DigestValidationError, match="unsupported"):
        validate_digest("<strong>Wrong</strong>")
    with pytest.raises(DigestValidationError, match="unbalanced"):
        validate_digest("<b>Wrong")
    with pytest.raises(DigestValidationError, match="invalid"):
        validate_digest("<a href='not-a-url'>Wrong</a>")


def test_strip_json_code_fence_with_thinking() -> None:
    from jobstack.digest.classify import _strip_json_code_fence

    raw = '<think>reason</think>```json\n{"items": []}\n```'
    assert _strip_json_code_fence(raw) == '{"items": []}'
