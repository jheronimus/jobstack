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


def test_assemble_digest_strips_markdown_and_entities_from_body() -> None:
    ad = _ad("1", "Product Manager")
    ad["responsibilities"] = "**Trust** the __model__: trust'n'safety"
    message, _ = assemble_digest(
        [ad],
        [
            {
                "fingerprint": "1",
                "fit": "strong",
                "score": 90,
                "reasons": ["**Хорошая роль** и `код`"],
            }
        ],
    )

    assert "**" not in message
    assert "__" not in message
    assert "`" not in message
    assert "&#x27;" not in message
    assert "trust'n'safety" in message
    assert "Хорошая роль" in message
    assert "- Trust the model: trust'n'safety" in message
    validate_digest(message)


def test_assemble_digest_flattens_markdown_links_in_body_fallback() -> None:
    ad = _ad("1", "Product Manager")
    ad["responsibilities"] = None
    ad["body"] = "[**SMM-менеджер**](https://dreamjob.ru/135869861) в Байбол"
    message, _ = assemble_digest(
        [ad],
        [
            {
                "fingerprint": "1",
                "fit": "weak",
                "score": 50,
                "reasons": ["Смежная роль"],
            }
        ],
    )

    assert "**" not in message
    assert "dreamjob.ru" not in message
    assert "- SMM-менеджер в Байбол" in message
    validate_digest(message)


def test_assemble_digest_bulletizes_semicolon_joined_responsibilities() -> None:
    ad = _ad("1", "Product Manager")
    ad["responsibilities"] = "Закупка рекламы в VK; поиск площадок; ведение отчетности"
    message, _ = assemble_digest(
        [ad],
        [
            {
                "fingerprint": "1",
                "fit": "strong",
                "score": 90,
                "reasons": ["Подходит"],
            }
        ],
    )

    assert "- Закупка рекламы в VK" in message
    assert "- поиск площадок" in message
    assert "- ведение отчетности" in message
    assert "; поиск площадок" not in message
    validate_digest(message)


def test_assemble_digest_bulletizes_newline_list_responsibilities() -> None:
    ad = _ad("1", "Product Manager")
    ad["responsibilities"] = (
        "- Развитие механики «Колесо призов»\n- Взаимодействие с командами\n- Контроль"
    )
    message, _ = assemble_digest(
        [ad],
        [
            {
                "fingerprint": "1",
                "fit": "strong",
                "score": 90,
                "reasons": ["Подходит"],
            }
        ],
    )

    assert "- Развитие механики «Колесо призов»" in message
    assert "- Взаимодействие с командами" in message
    assert "- Контроль" in message
    validate_digest(message)


def test_assemble_digest_splits_long_prose_responsibilities_into_sentences() -> None:
    ad = _ad("1", "Product Manager")
    ad["responsibilities"] = (
        "Придумывать идеи для интеграций, писать сценарии, адаптировать под блогера "
        "и площадку, дорабатывать по правкам и следить за сроками всех этапов. "
        "Требования: опыт написания сценариев для рекламы, понимание площадок, "
        "внимательность к деталям."
    )
    message, _ = assemble_digest(
        [ad],
        [
            {
                "fingerprint": "1",
                "fit": "strong",
                "score": 90,
                "reasons": ["Подходит"],
            }
        ],
    )

    assert message.count("\n- ") >= 2
    assert (
        "- Требования: опыт написания сценариев для рекламы, понимание площадок,"
        in message
    )
    validate_digest(message)


def test_assemble_digest_bulletizes_body_fallback_for_single_job_post() -> None:
    ad = _ad("1", "Product Manager")
    ad["responsibilities"] = None
    ad["body"] = "Полное описание вакансии единственной в посте"
    message, _ = assemble_digest(
        [ad],
        [
            {
                "fingerprint": "1",
                "fit": "strong",
                "score": 90,
                "reasons": ["Подходит"],
            }
        ],
    )

    assert "- Полное описание вакансии единственной в посте" in message
    validate_digest(message)


def test_assemble_digest_omits_body_fallback_for_split_multi_job_post() -> None:
    shared = "multi-post-fingerprint"
    first = _ad("a", "Head of product analytics")
    first["source_fingerprint"] = shared
    first["responsibilities"] = "- Управлять командами"
    second = _ad("b", "Заместитель коммерческого директора")
    second["source_fingerprint"] = shared
    second["responsibilities"] = None
    second["body"] = "Описание другой вакансии из того же поста"
    classifications = [
        {
            "fingerprint": "a",
            "fit": "strong",
            "score": 90,
            "reasons": ["Подходит"],
        },
        {
            "fingerprint": "b",
            "fit": "strong",
            "score": 80,
            "reasons": ["Тоже подходит"],
        },
    ]

    message, _ = assemble_digest([first, second], classifications)

    assert "Управлять командами" in message
    assert "Описание другой вакансии из того же поста" not in message
    assert "Заместитель коммерческого директора" in message
    validate_digest(message)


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
    from jobstack.agent.prompt import strip_json_code_fence

    raw = '<think>reason</think>```json\n{"items": []}\n```'
    assert strip_json_code_fence(raw) == '{"items": []}'
