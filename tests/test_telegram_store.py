"""Unit tests for Telegram store and extraction helper functions."""

from __future__ import annotations

import json
from typing import Any

from jobstack.storage.db import get_connection, run_migrations
from jobstack.telegram.store import (
    _compute_fingerprint,
    _extract_contacts,
    detect_work_mode,
    load_channel_checkpoints,
    parse_salary,
    save_channel_checkpoints,
    save_normalized_ads,
    save_raw_posts,
)


def test_compute_fingerprint() -> None:
    """Test generating a stable SHA-256 fingerprint from text."""
    text = "Vacancy: Product Manager"
    fp1 = _compute_fingerprint(text)
    fp2 = _compute_fingerprint(text)
    assert len(fp1) == 64
    assert fp1 == fp2
    assert fp1 != _compute_fingerprint("different text")


def test_detect_work_mode() -> None:
    """Test extracting WorkMode enums from varied text contexts."""
    assert detect_work_mode("Работа на удаленке") == "remote"
    assert detect_work_mode("Гибридный график работы") == "hybrid"
    assert detect_work_mode("Работа в офисе в Москве") == "office"
    assert detect_work_mode("Удаленка или гибрид") == "remote_or_hybrid"
    assert detect_work_mode("Ищем крутого продакта") == "unclear"


def test_extract_contacts() -> None:
    """Test extracting emails, handles, and urls from text."""
    text = "Contact hr@company.com or @hr_manager or apply at https://company.com/apply"
    contacts = _extract_contacts(text)
    assert "hr@company.com" in contacts
    assert "@hr_manager" in contacts
    assert "https://company.com/apply" in contacts
    assert len(contacts) == 3


def test_parse_salary() -> None:
    """Test parsing complex salary range representations."""
    # Test range
    s1 = parse_salary("ЗП от 100 000 до 150 000 руб")
    assert s1 is not None
    assert s1["from_amount"] == 100000
    assert s1["to_amount"] == 150000
    assert s1["currency"] == "руб"

    # Test single
    s2 = parse_salary("доход до 3000$")
    assert s2 is not None
    assert s2["from_amount"] is None
    assert s2["to_amount"] == 3000
    assert s2["currency"] == "$"

    # Test none
    assert parse_salary("Обсуждается на собеседовании") is None


def test_save_raw_posts(tmp_path: Any) -> None:
    """Test saving raw posts and ensuring duplicates are ignored."""
    conn = get_connection(tmp_path / "test.db")
    run_migrations(conn)

    posts = [
        {
            "channel_id": 1,
            "message_id": 101,
            "folder": "HR",
            "published_at": "2026-07-02T12:00:00Z",
            "text": "Job ad text",
            "url": "https://t.me/c/1/101",
        }
    ]

    # Save once
    save_raw_posts(conn, posts)

    cursor = conn.cursor()
    cursor.execute("SELECT COUNT(*) FROM raw_telegram_posts;")
    assert cursor.fetchone()[0] == 1

    # Save again (ignore constraint conflict)
    save_raw_posts(conn, posts)
    cursor.execute("SELECT COUNT(*) FROM raw_telegram_posts;")
    assert cursor.fetchone()[0] == 1

    conn.close()


def test_load_and_save_channel_checkpoints(tmp_path: Any) -> None:
    """Persist channel high-water marks monotonically."""
    conn = get_connection(tmp_path / "checkpoints.db")
    run_migrations(conn)

    assert load_channel_checkpoints(conn) == {}

    save_channel_checkpoints(
        conn,
        {10: 123, 20: 456},
        "2026-07-02T12:00:00+00:00",
    )
    assert load_channel_checkpoints(conn) == {10: 123, 20: 456}

    save_channel_checkpoints(conn, {10: 124}, "2026-07-02T13:00:00+00:00")
    assert load_channel_checkpoints(conn) == {10: 124, 20: 456}

    save_channel_checkpoints(conn, {10: 100}, "2026-07-02T14:00:00+00:00")
    assert load_channel_checkpoints(conn) == {10: 124, 20: 456}

    conn.close()


def test_save_normalized_ads(tmp_path: Any) -> None:
    """Test normalising and upserting ads with update constraints."""
    conn = get_connection(tmp_path / "test.db")
    run_migrations(conn)

    posts = [
        {
            "source_fingerprint": "raw-source-202",
            "channel_id": 2,
            "message_id": 202,
            "folder": "HR",
            "published_at": "2026-07-02T12:00:00Z",
            "text": "Product Manager. Remote. ЗП от 1500$. Contacts: @hr_manager.",
            "url": "https://t.me/c/2/202",
            "channel_username": "products_chan",
            "channel_title": "Products Channel",
        }
    ]

    save_normalized_ads(conn, posts)

    cursor = conn.cursor()
    cursor.execute("SELECT * FROM ads;")
    row = cursor.fetchone()
    assert row is not None
    assert row["source"] == "telegram"
    assert row["source_fingerprint"] == "raw-source-202"
    assert row["work_mode"] == "remote"
    assert "@hr_manager" in json.loads(row["contacts"])
    assert json.loads(row["salary"])["from_amount"] == 1500
    assert row["added_at"] == row["updated_at"]

    # Re-run the same source after AI normalization and refresh structured fields.
    posts[0]["title"] = "Senior Product Manager"
    posts[0]["employer"] = "Acme"
    save_normalized_ads(conn, posts)
    cursor.execute("SELECT COUNT(*) FROM ads;")
    assert cursor.fetchone()[0] == 1
    cursor.execute("SELECT title, employer FROM ads;")
    refreshed = cursor.fetchone()
    assert refreshed["title"] == "Senior Product Manager"
    assert refreshed["employer"] == "Acme"

    conn.close()
