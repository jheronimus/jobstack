#!/usr/bin/env python3
"""Container entry point that runs database migrations and starts the application."""

from __future__ import annotations

import sys
from pathlib import Path

# Add src/ directory to python path
repo_root = Path(__file__).resolve().parents[2]
src_dir = repo_root / "src"
sys.path.insert(0, str(src_dir))

from jobstack.storage.db import get_connection, run_migrations
from jobstack.settings import DB_PATH
from main import main as run_app


def main() -> None:
    # Run migrations
    print(f"Running database migrations on database: {DB_PATH}")
    # Ensure parent directory exists
    DB_PATH.parent.mkdir(parents=True, exist_ok=True)
    conn = get_connection(DB_PATH)
    run_migrations(conn)
    conn.close()
    print("Database migrations completed successfully.")

    # Start the FastAPI/uvicorn application
    run_app()


if __name__ == "__main__":
    main()
