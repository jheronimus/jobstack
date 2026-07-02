"""Pytest configuration and global isolation fixtures."""

from __future__ import annotations

import os
from pathlib import Path
from typing import Generator

import pytest

import jobstack.bot.auth
import jobstack.bot.setup
import jobstack.server.app
import jobstack.server.dashboard
import jobstack.server.headhunter
import jobstack.server.personal
import jobstack.server.runners
import jobstack.server.schedule
import jobstack.server.users
import jobstack.settings
import jobstack.storage.db
from jobstack.storage.db import get_connection, run_migrations


@pytest.fixture(autouse=True)
def test_db_isolation(tmp_path: Path) -> Generator[None, None, None]:  # noqa: C901
    """Globally isolate DB_PATH and patch all loaded module references in-place."""
    db_file = tmp_path / "test_run.db"
    orig_env = os.environ.get("DB_PATH")
    os.environ["DB_PATH"] = str(db_file)

    # Patch in-place
    orig_settings = jobstack.settings.DB_PATH
    orig_app = getattr(jobstack.server.app, "DB_PATH", None)
    orig_dashboard = getattr(jobstack.server.dashboard, "DB_PATH", None)
    orig_runners = getattr(jobstack.server.runners, "DB_PATH", None)
    orig_schedule = getattr(jobstack.server.schedule, "DB_PATH", None)
    orig_users = getattr(jobstack.server.users, "DB_PATH", None)
    orig_auth = getattr(jobstack.bot.auth, "DB_PATH", None)
    orig_setup = getattr(jobstack.bot.setup, "DB_PATH", None)
    orig_personal = getattr(jobstack.server.personal, "DB_PATH", None)
    orig_headhunter = getattr(jobstack.server.headhunter, "DB_PATH", None)

    jobstack.settings.DB_PATH = db_file
    jobstack.server.app.DB_PATH = db_file
    jobstack.server.dashboard.DB_PATH = db_file
    jobstack.server.runners.DB_PATH = db_file
    jobstack.server.schedule.DB_PATH = db_file
    jobstack.server.users.DB_PATH = db_file
    jobstack.bot.auth.DB_PATH = db_file
    jobstack.bot.setup.DB_PATH = db_file
    jobstack.server.personal.DB_PATH = db_file
    jobstack.server.headhunter.DB_PATH = db_file

    conn = get_connection(db_file)
    run_migrations(conn)
    conn.close()

    yield

    # Restore in-place
    jobstack.settings.DB_PATH = orig_settings
    if orig_app is not None:
        jobstack.server.app.DB_PATH = orig_app
    if orig_dashboard is not None:
        jobstack.server.dashboard.DB_PATH = orig_dashboard
    if orig_runners is not None:
        jobstack.server.runners.DB_PATH = orig_runners
    if orig_schedule is not None:
        jobstack.server.schedule.DB_PATH = orig_schedule
    if orig_users is not None:
        jobstack.server.users.DB_PATH = orig_users
    if orig_auth is not None:
        jobstack.bot.auth.DB_PATH = orig_auth
    if orig_setup is not None:
        jobstack.bot.setup.DB_PATH = orig_setup
    if orig_personal is not None:
        jobstack.server.personal.DB_PATH = orig_personal
    if orig_headhunter is not None:
        jobstack.server.headhunter.DB_PATH = orig_headhunter

    if orig_env is not None:
        os.environ["DB_PATH"] = orig_env
    else:
        os.environ.pop("DB_PATH", None)
