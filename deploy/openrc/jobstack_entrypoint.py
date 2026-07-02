#!/usr/bin/env python3
"""Wrapper entry point matching the path expected by the systemd service file."""

from __future__ import annotations

import sys
from pathlib import Path


def main() -> None:
    repo_root = Path(__file__).resolve().parents[2]
    src_dir = repo_root / "src"
    sys.path.insert(0, str(src_dir))

    from main import main as run

    run()


if __name__ == "__main__":
    main()
