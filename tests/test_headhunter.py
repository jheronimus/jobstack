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
from jobstack.headhunter.refresh import (
    build_visit_schedule,
    harvest_live_urls,
    parse_activity_percent,
    run_activity,
)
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


@pytest.mark.anyio
async def test_raise_resumes(tmp_path: Path) -> None:
    """Assert raise_resumes invokes button clicks."""
    import importlib

    raise_mod = importlib.import_module("jobstack.headhunter.raise")
    raise_resumes = raise_mod.raise_resumes

    cookies_path = tmp_path / "cookies.json"
    cookies_path.write_text(json.dumps([{"name": "a", "value": "b"}]))

    with patch("jobstack.headhunter.raise.make_hh_session") as mock_session:
        driver = MagicMock()
        driver.current_url = "https://hh.ru/applicant/my_resumes"
        # Avoid unauthenticated mock check triggers
        driver.find_elements.return_value = []

        btn = MagicMock()
        btn.is_displayed.return_value = True
        btn.is_enabled.return_value = True
        btn.get_attribute.return_value = "resume"

        resume = MagicMock()
        resume.get_attribute.side_effect = lambda k: (
            "123" if k == "data-qa-id" else None
        )
        btn.find_element.return_value = resume

        # Return the button only once to prevent infinite loop
        called = False

        def mock_find_elements(by: Any, selector: Any) -> list[Any]:
            nonlocal called
            qa = '//*[contains(@data-qa, "resume-update-button")]'
            if selector == qa and not called:
                called = True
                return [btn]
            return []

        driver.find_elements.side_effect = mock_find_elements
        mock_session.return_value.__enter__.return_value = driver

        result = await raise_resumes(cookies_path, raise_window_minutes=1)
        assert result == raise_mod.RaiseResult(discovered=1, actionable=1, raised=1)
        btn.click.assert_called_once()


@pytest.mark.anyio
async def test_raise_resumes_multiple_controls(tmp_path: Path) -> None:
    """Assert raise_resumes clicks every actionable control with a unique key."""
    import importlib

    raise_mod = importlib.import_module("jobstack.headhunter.raise")
    raise_resumes = raise_mod.raise_resumes

    cookies_path = tmp_path / "cookies.json"
    cookies_path.write_text(json.dumps([{"name": "a", "value": "b"}]))

    def make_btn(qa_id: str) -> MagicMock:
        btn = MagicMock()
        btn.is_displayed.return_value = True
        btn.is_enabled.return_value = True
        resume = MagicMock()
        resume.get_attribute.side_effect = lambda k: (
            qa_id if k == "data-qa-id" else None
        )
        btn.find_element.return_value = resume
        return btn

    btn1 = make_btn("111")
    btn2 = make_btn("222")

    with patch("jobstack.headhunter.raise.make_hh_session") as mock_session:
        driver = MagicMock()
        driver.current_url = "https://hh.ru/applicant/my_resumes"
        driver.find_elements.return_value = []

        calls: list[int] = []

        def mock_find_elements(by: Any, selector: Any) -> list[Any]:
            qa = '//*[contains(@data-qa, "resume-update-button")]'
            if selector != qa:
                return []
            if len(calls) == 0:
                calls.append(1)
                return [btn1, btn2]
            if len(calls) == 1:
                calls.append(2)
                # After first click and reload only the second remains actionable.
                return [btn2]
            return []

        driver.find_elements.side_effect = mock_find_elements
        mock_session.return_value.__enter__.return_value = driver

        result = await raise_resumes(cookies_path, raise_window_minutes=1)
        assert result.raised == 2
        btn1.click.assert_called_once()
        assert btn2.click.call_count == 1


@pytest.mark.anyio
@pytest.mark.anyio
async def test_raise_resumes_cooldown_only(tmp_path: Path) -> None:
    """Assert raise_resumes returns zero when controls are not actionable."""
    import importlib

    raise_mod = importlib.import_module("jobstack.headhunter.raise")
    raise_resumes = raise_mod.raise_resumes

    cookies_path = tmp_path / "cookies.json"
    cookies_path.write_text(json.dumps([{"name": "a", "value": "b"}]))

    btn = MagicMock()
    btn.is_displayed.return_value = True
    btn.is_enabled.return_value = False  # cooldown state

    with patch("jobstack.headhunter.raise.make_hh_session") as mock_session:
        driver = MagicMock()
        driver.current_url = "https://hh.ru/applicant/my_resumes"
        driver.find_elements.return_value = []

        qa = '//*[contains(@data-qa, "resume-update-button")]'

        def mock_find_elements(by: Any, selector: Any) -> list[Any]:
            return [btn] if selector == qa else []

        driver.find_elements.side_effect = mock_find_elements
        mock_session.return_value.__enter__.return_value = driver

        result = await raise_resumes(cookies_path, raise_window_minutes=1)
        assert result == raise_mod.RaiseResult(discovered=1, actionable=0, raised=0)
        btn.click.assert_not_called()


def test_parse_activity_percent() -> None:
    """Assert parse_activity_percent extracts active percentage."""
    assert parse_activity_percent("Ваша активность 98%") == 98
    with pytest.raises(ValueError):
        parse_activity_percent("Invalid text card")


def test_build_visit_schedule() -> None:
    """Assert build_visit_schedule generates correct length delay list."""
    assert build_visit_schedule(0, 10) == []
    assert build_visit_schedule(5, 0) == [0.0, 0.0, 0.0, 0.0, 0.0]
    delays = build_visit_schedule(3, 10)
    assert len(delays) == 3
    assert all(d >= 0 for d in delays)


@pytest.mark.anyio
async def test_run_activity(tmp_path: Path, db_conn: sqlite3.Connection) -> None:
    """Assert run_activity fetches DB URLs and triggers visits."""
    cookies_path = tmp_path / "cookies.json"
    cookies_path.write_text(json.dumps([{"name": "a", "value": "b"}]))

    # Seed database with mock Headhunter vacancy URLs
    job1 = {
        "_vacancy_id": "888",
        "title": "Ad 1",
        "description": "desc 1",
        "datePosted": "2026-07-02T12:00:00Z",
    }
    job2 = {
        "_vacancy_id": "889",
        "title": "Ad 2",
        "description": "desc 2",
        "datePosted": "2026-07-02T12:00:00Z",
    }
    save_normalized_ads(db_conn, [job1, job2])

    with patch("jobstack.headhunter.refresh.make_hh_session") as mock_session:
        driver = MagicMock()
        driver.current_url = "https://hh.ru/"
        # Mock elements to pass authentication and card queries
        driver.find_elements.return_value = []
        card = MagicMock()
        card.text = "Ваша активность 80%"
        driver.find_element.return_value = card
        mock_session.return_value.__enter__.return_value = driver

        visited = await run_activity(
            db_conn,
            cookies_path,
            max_visits=2,
            target_percent=84,
            spread_minutes=0,
            search_queries=["marketing"],
        )
        assert visited == 2


def test_harvest_live_urls() -> None:
    """Assert harvest_live_urls navigates and extracts links."""
    driver = MagicMock()
    link = MagicMock()
    link.get_attribute.return_value = "https://hh.ru/vacancy/777"
    driver.find_elements.return_value = [link]
    urls = harvest_live_urls(driver, ["dev"], count_needed=1)
    assert urls == ["https://hh.ru/vacancy/777"]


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
async def test_fetch_vacancies(tmp_path: Path) -> None:
    """Assert fetch_vacancies scrapes IDs and detail pages."""
    cookies_path = tmp_path / "cookies.json"
    cookies_path.write_text(json.dumps([{"name": "a", "value": "b"}]))

    with patch("jobstack.headhunter.fetch.make_hh_session") as mock_session:
        driver = MagicMock()
        # Avoid auth check failure
        driver.find_elements.return_value = []
        link = MagicMock()
        link.get_attribute.return_value = "https://hh.ru/vacancy/111"

        def mock_find(by: Any, selector: Any) -> list[Any]:
            if "vacancy" in selector:
                return [link]
            return []

        driver.find_elements.side_effect = mock_find
        ld = '<script type="application/ld+json">{"@type": "JobPosting"}</script>'
        driver.page_source = ld
        mock_session.return_value.__enter__.return_value = driver

        vacancies = await fetch_vacancies(
            cookies_path, search_queries=["leads"], limit_per_query=1
        )
        assert len(vacancies) == 1
        assert vacancies[0]["_vacancy_id"] == "111"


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
