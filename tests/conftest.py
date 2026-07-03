"""Pytest configuration and global isolation fixtures."""

from __future__ import annotations

import os
from pathlib import Path
from typing import Generator

import pytest

import jobstack.server.app
import jobstack.settings
from jobstack.storage.db import get_connection, run_migrations


@pytest.fixture(autouse=True)
def test_db_isolation(tmp_path: Path) -> Generator[None, None, None]:
    """Globally isolate DB_PATH and patch the process boundary reference."""
    db_file = tmp_path / "test_run.db"
    orig_env = os.environ.get("DB_PATH")
    os.environ["DB_PATH"] = str(db_file)

    orig_settings = jobstack.settings.DB_PATH
    orig_app = getattr(jobstack.server.app, "DB_PATH", None)

    jobstack.settings.DB_PATH = db_file
    jobstack.server.app.DB_PATH = db_file
    jobstack.server.app.app.state.db_path = db_file

    conn = get_connection(db_file)
    run_migrations(conn)
    conn.close()

    yield

    jobstack.settings.DB_PATH = orig_settings
    if orig_app is not None:
        jobstack.server.app.DB_PATH = orig_app

    if orig_env is not None:
        os.environ["DB_PATH"] = orig_env
    else:
        os.environ.pop("DB_PATH", None)
