"""Shared Telethon user client holder.

All Telegram session access (auth status checks, channel collection) must
use the single client owned by the application. Opening the session file
from multiple Telethon clients concurrently causes SQLite write locks
("database is locked") on the Telethon session database.
"""

from __future__ import annotations

import threading
from typing import Any

_lock = threading.Lock()
_client: Any | None = None


def get_shared_client() -> Any | None:
    """Return the shared Telethon client, or None if not connected."""
    return _client


def set_shared_client(client: Any | None) -> None:
    """Install (or clear, with ``None``) the shared Telethon client."""
    global _client
    with _lock:
        _client = client
