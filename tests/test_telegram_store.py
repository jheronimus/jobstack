"""Unit tests for Telegram store and extraction helper functions."""

from __future__ import annotations

import json
from datetime import datetime, timedelta, timezone
from typing import Any

from jobstack.storage.ads import (
    _extract_contacts,
    build_ad_row,
    detect_work_mode,
    parse_salary,
    prune_retained_data,
)
from jobstack.storage.db import get_connection, run_migrations
from jobstack.telegram.store import (
    _compute_fingerprint,
    load_channel_checkpoints,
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


def test_prune_retained_data(tmp_path: Any) -> None:
    """Prune only large records strictly older than their retention boundary."""
    conn = get_connection(tmp_path / "retention.db")
    run_migrations(conn)
    now = datetime(2026, 7, 10, 12, tzinfo=timezone.utc)
    raw_cutoff = now - timedelta(days=7)
    ad_cutoff = now - timedelta(days=90)
    attempt_cutoff = now - timedelta(days=30)

    for message_id, fetched_at in enumerate(
        (
            raw_cutoff - timedelta(seconds=1),
            raw_cutoff,
            raw_cutoff + timedelta(seconds=1),
        ),
        start=1,
    ):
        conn.execute(
            "INSERT INTO raw_telegram_posts VALUES (?, ?, 'HR', '{}', ?, ?);",
            (1, message_id, fetched_at.isoformat(), f"raw-{message_id}"),
        )
    for fingerprint, added_at in (
        ("old-ad", ad_cutoff - timedelta(seconds=1)),
        ("boundary-ad", ad_cutoff),
        ("new-ad", ad_cutoff + timedelta(seconds=1)),
    ):
        conn.execute(
            """INSERT INTO ads (
                fingerprint, source, published_at, added_at, updated_at,
                body, work_mode, contacts
            ) VALUES (?, 'telegram', ?, ?, ?, 'body', 'unclear', '[]');""",
            (fingerprint, added_at.isoformat(), added_at.isoformat(), now.isoformat()),
        )
    for attempt, created_at in enumerate(
        (
            attempt_cutoff - timedelta(seconds=1),
            attempt_cutoff,
            attempt_cutoff + timedelta(seconds=1),
        ),
        start=1,
    ):
        conn.execute(
            """INSERT INTO ai_attempts (
                run_id, stage, batch_id, attempt, fingerprints_json, item_count,
                input_tokens, reserved_output_tokens, duration_ms, action, outcome,
                repaired_fields_json, created_at
            ) VALUES (1, 'normalize', ?, ?, '[]', 0, 0, 0, 0,
                      'none', 'success', '[]', ?);""",
            (f"batch-{attempt}", attempt, created_at.isoformat()),
        )
    conn.execute(
        "INSERT INTO telegram_channel_checkpoints VALUES (1, 99, ?);",
        (now.isoformat(),),
    )
    conn.execute(
        "INSERT INTO collection_runs (started_at, status) VALUES (?, 'success');",
        (now.isoformat(),),
    )
    conn.execute(
        "INSERT INTO users (telegram_id, status, is_me) VALUES (1, 'approved', 1);"
    )
    conn.execute(
        "INSERT INTO digests (telegram_id, created_at, digest_text) "
        "VALUES (1, ?, 'digest');",
        (now.isoformat(),),
    )
    conn.commit()

    prune_retained_data(conn, now)

    assert [
        row[0]
        for row in conn.execute(
            "SELECT message_id FROM raw_telegram_posts ORDER BY message_id"
        )
    ] == [2, 3]
    assert [
        row[0]
        for row in conn.execute("SELECT fingerprint FROM ads ORDER BY fingerprint")
    ] == ["boundary-ad", "new-ad"]
    assert [
        row[0]
        for row in conn.execute("SELECT attempt FROM ai_attempts ORDER BY attempt")
    ] == [2, 3]
    assert (
        conn.execute("SELECT COUNT(*) FROM telegram_channel_checkpoints").fetchone()[0]
        == 1
    )
    assert conn.execute("SELECT COUNT(*) FROM collection_runs").fetchone()[0] == 1
    assert conn.execute("SELECT COUNT(*) FROM digests").fetchone()[0] == 1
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


def test_build_ad_row_all_branches() -> None:
    """Test all branches of build_ad_row to ensure high coverage."""
    now = "2026-07-02T12:00:00Z"

    # Test 1: text fallback keys (body, description)
    p1 = {"body": "My Body Text", "source": "custom_source"}
    r1 = build_ad_row(p1, source=p1["source"], now=now)
    assert r1["body"] == "My Body Text"
    assert r1["source"] == "custom_source"

    p2 = {"description": "My Description Text"}
    r2 = build_ad_row(p2, source="telegram", now=now)
    assert r2["body"] == "My Description Text"

    # Test 2: salary as a valid and invalid JSON string
    p3 = {"text": "Job ad text", "salary": '{"from_amount": 1000, "currency": "$"}'}
    r3 = build_ad_row(p3, source="telegram", now=now)
    assert json.loads(r3["salary"])["from_amount"] == 1000

    p4 = {"text": "Job ad text", "salary": "invalid-json-string"}
    r4 = build_ad_row(p4, source="telegram", now=now)
    assert r4["salary"] is None

    # Test 3: channel fallbacks (channel_title, channel)
    p5 = {"text": "Job ad text", "channel_title": "My Title"}
    r5 = build_ad_row(p5, source="telegram", now=now)
    assert r5["channel"] == "My Title"

    p6 = {"text": "Job ad text", "channel": "My Channel"}
    r6 = build_ad_row(p6, source="telegram", now=now)
    assert r6["channel"] == "My Channel"

    # Test 4: work mode/mode and employer/company fallbacks
    p7 = {"text": "Job ad text", "mode": "remote", "company": "My Company"}
    r7 = build_ad_row(p7, source="telegram", now=now)
    assert r7["work_mode"] == "remote"
    assert r7["employer"] == "My Company"

    # Test 5: custom fingerprint
    p8 = {"text": "Job ad text", "fingerprint": "custom_fp"}
    r8 = build_ad_row(p8, source="telegram", now=now)
    assert r8["fingerprint"] == "custom_fp"
