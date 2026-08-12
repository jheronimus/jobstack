"""Unit tests for the Headhunter automation and persistence modules."""

from __future__ import annotations

import asyncio
import json
import sqlite3
from pathlib import Path
from typing import Any
from unittest.mock import MagicMock, patch

import pytest

from jobstack.agent.batch import ContextBudget
from jobstack.headhunter.auth import (
    check_hh_auth,
    get_firefox_binary,
    is_unauthenticated,
    make_hh_session,
)
from jobstack.headhunter.enrich import (
    _parse_responsibilities_response,
    enrich_hh_responsibilities,
)
from jobstack.headhunter.fetch import fetch_vacancies, find_first_ld_json
from jobstack.headhunter.normalize import strip_html
from jobstack.headhunter.store import save_normalized_ads, save_raw_jobs
from jobstack.storage.db import run_migrations


@pytest.fixture
def anyio_backend() -> str:
    """Force anyio to use asyncio backend for these tests."""
    return "asyncio"


@pytest.fixture
def db_conn() -> sqlite3.Connection:
    """Create an in-memory SQLite connection with migrations applied."""
    conn = sqlite3.connect(":memory:")
    conn.row_factory = sqlite3.Row
    run_migrations(conn)
    return conn


def test_strip_html() -> None:
    """Assert strip_html removes HTML tags and collapses spacing."""
    html = "<div><p>Hello  </p> <span>World!</span></div>"
    assert strip_html(html) == "Hello World!"


def test_save_raw_jobs(db_conn: sqlite3.Connection) -> None:
    """Assert save_raw_jobs writes job payload to DB."""
    job = {
        "_vacancy_id": "12345",
        "title": "Product Lead",
        "description": "<div>Leading role</div>",
    }
    save_raw_jobs(db_conn, [job])
    cursor = db_conn.cursor()
    cursor.execute("SELECT * FROM raw_headhunter_jobs WHERE vacancy_id = '12345';")
    row = cursor.fetchone()
    assert row is not None
    assert row["vacancy_id"] == "12345"
    payload = json.loads(row["payload_json"])
    assert payload["title"] == "Product Lead"


def test_save_normalized_ads(db_conn: sqlite3.Connection) -> None:
    """Assert save_normalized_ads normalizes HH details and saves to ads table."""
    job = {
        "_vacancy_id": "999",
        "title": "Marketing Expert",
        "description": "Must have remote experience.",
        "hiringOrganization": {"name": "TestCorp"},
        "jobLocation": {
            "address": {
                "addressLocality": "Moscow",
                "addressCountry": "Russia",
            }
        },
        "datePosted": "2026-07-02T12:00:00Z",
    }
    save_normalized_ads(db_conn, [job])
    cursor = db_conn.cursor()
    cursor.execute("SELECT * FROM ads WHERE source = 'hh';")
    row = cursor.fetchone()
    assert row is not None
    assert row["title"] == "Marketing Expert"
    assert row["employer"] == "TestCorp"
    assert row["location"] == "Moscow"
    assert row["work_mode"] == "remote"


def test_parse_responsibilities_response_maps_known_ids() -> None:
    raw = (
        '{"items": [{"source_fingerprint": "111", "responsibilities": "- A\\n- B"},'
        '{"source_fingerprint": "999", "responsibilities": "- C"}]}'
    )
    prepared = [
        {
            "fingerprint": "fp111",
            "source_fingerprint": "111",
            "payload": {"source_fingerprint": "111", "text": "x"},
        }
    ]
    assert _parse_responsibilities_response(raw, prepared) == [("111", "- A\n- B")]


def test_parse_responsibilities_response_skips_unknown_and_empty() -> None:
    raw = (
        '{"items": [{"source_fingerprint": "111", "responsibilities": "  "},'
        '{"source_fingerprint": "unknown", "responsibilities": "- X"}]}'
    )
    prepared = [
        {
            "fingerprint": "fp111",
            "source_fingerprint": "111",
            "payload": {"source_fingerprint": "111", "text": "x"},
        }
    ]
    assert _parse_responsibilities_response(raw, prepared) == []


def test_enrich_hh_responsibilities_merges_and_passes_through(
    db_conn: sqlite3.Connection,
) -> None:
    """Assert enrichment merges extracted responsibilities per vacancy id."""
    vacancies = [
        {"_vacancy_id": "111", "description": "Full text", "title": "PM"},
        {"_vacancy_id": "222", "description": "Full text", "title": "PO"},
        {
            "_vacancy_id": "333",
            "description": "Full text",
            "title": "Done",
            "responsibilities": "- Already there",
        },
    ]
    with patch(
        "jobstack.headhunter.enrich.run_prompt_batch",
        new_callable=lambda: _FakeRunPromptBatch({"111": "- A\n- B", "222": "- C"}),
    ):
        enriched = asyncio.run(
            enrich_hh_responsibilities(
                vacancies,
                "key",
                "https://endpoint/v1",
                "model",
                "prompt",
                run_id=1,
                attempt_conn=db_conn,
                budget=ContextBudget(),
            )
        )

    by_id = {str(v["_vacancy_id"]): v for v in enriched}
    assert by_id["111"]["responsibilities"] == "- A\n- B"
    assert by_id["222"]["responsibilities"] == "- C"
    assert by_id["333"]["responsibilities"] == "- Already there"


def test_save_normalized_ads_persists_enriched_responsibilities(
    db_conn: sqlite3.Connection,
) -> None:
    """Assert HH ads persist an extracted responsibilities value."""
    job = {
        "_vacancy_id": "777",
        "title": "Product Lead",
        "description": "<div>Leading role</div>",
        "responsibilities": "- Веди проект\n- Соблюдай сроки",
    }
    save_normalized_ads(db_conn, [job])
    row = db_conn.execute(
        "SELECT responsibilities FROM ads WHERE source = 'hh' "
        "AND title = 'Product Lead';"
    ).fetchone()
    assert row is not None
    assert row[0] == "- Веди проект\n- Соблюдай сроки"


def test_get_firefox_binary() -> None:
    """Assert binary path resolution checks fallback paths."""
    with patch("os.getenv", return_value="/custom/firefox/path"):
        with patch("pathlib.Path.exists", return_value=True):
            assert get_firefox_binary() == "/custom/firefox/path"


def test_is_unauthenticated() -> None:
    """Assert is_unauthenticated flags unauthenticated states."""
    driver = MagicMock()
    driver.current_url = "https://hh.ru/account/login"
    assert is_unauthenticated(driver) is True

    driver.current_url = "https://hh.ru/applicant/my_resumes"
    driver.find_elements.return_value = []
    assert is_unauthenticated(driver) is False


def test_check_hh_auth(tmp_path: Path) -> None:
    """Assert check_hh_auth parses status correctly."""
    cookies_path = tmp_path / "hh_cookies.json"
    status, msg = check_hh_auth(cookies_path, "https://hh.ru/")
    assert status is False
    assert "missing" in msg

    cookies_path.write_text(json.dumps([{"name": "test", "value": "val"}]))
    with patch("jobstack.headhunter.auth.make_hh_session") as mock_session:
        mock_driver = MagicMock()
        mock_driver.current_url = "https://hh.ru/applicant/my_resumes"
        mock_driver.find_elements.return_value = []
        mock_session.return_value.__enter__.return_value = mock_driver

        status, msg = check_hh_auth(cookies_path, "https://hh.ru/")
        assert status is True
        assert msg == "Authenticated"


@patch("selenium.webdriver.Firefox")
def test_make_hh_session(mock_ff: MagicMock) -> None:
    """Assert make_hh_session instantiates and injects cookies."""
    mock_driver = MagicMock()
    mock_ff.return_value = mock_driver
    cookies = [{"name": "foo", "value": "bar", "domain": ".hh.ru"}]
    with make_hh_session(cookies, "https://hh.ru/") as driver:
        assert driver == mock_driver
    mock_driver.quit.assert_called_once()


def test_find_first_ld_json() -> None:
    """Assert find_first_ld_json parses ld+json tags."""
    html = """
    <html>
      <script type="application/ld+json">
        {"@type": "JobPosting", "title": "Lead"}
      </script>
    </html>
    """
    payload = find_first_ld_json(html)
    assert payload is not None
    assert payload["@type"] == "JobPosting"


@pytest.mark.anyio
async def test_fetch_vacancies() -> None:
    """Assert fetch_vacancies scrapes IDs from search pages and ld+json details."""
    search_html = (
        '<a class="serp-item" href="https://hh.ru/vacancy/111">One</a>'
        '<a class="serp-item" href="https://hh.ru/vacancy/222">Two</a>'
    )
    detail_html = (
        '<script type="application/ld+json">'
        '{"@type": "JobPosting", "title": "Lead"}</script>'
    )

    def fake_get(session: Any, url: str) -> str:
        if "/search/vacancy" in url:
            return search_html
        if "/vacancy/" in url:
            return detail_html
        return "<html></html>"

    with patch("jobstack.headhunter.fetch._get", side_effect=fake_get):
        vacancies = await fetch_vacancies(search_queries=["leads"], limit_per_query=1)
    assert len(vacancies) == 1
    assert vacancies[0]["_vacancy_id"] == "111"
    assert vacancies[0]["title"] == "Lead"


def test_jitter_stays_within_window() -> None:
    """Assert _jitter keeps delays inside the randomized window."""
    from jobstack.headhunter.fetch import _jitter

    for base in (0.0, 1.0, 1.5):
        for _ in range(100):
            delay = _jitter(base)
            assert delay >= 0.5 * base - 1e-9
            assert delay <= 1.6 * base + 1e-9


class _FakeRunPromptBatch:
    """Async-callable stand-in for run_prompt_batch."""

    def __init__(self, results: dict[str, str]) -> None:
        self._results = results

    async def __call__(
        self, records: list[dict[str, Any]], **kwargs: object
    ) -> list[tuple[str, str]]:
        return [
            (
                str(record["source_fingerprint"]),
                self._results[record["source_fingerprint"]],
            )
            for record in records
            if record["source_fingerprint"] in self._results
        ]
