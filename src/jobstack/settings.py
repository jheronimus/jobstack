"""Bootstrap configurations loaded from environment variables."""

from __future__ import annotations

import os
from pathlib import Path

# Database path
DB_PATH = Path(os.getenv("DB_PATH", "jobstack.db"))

# Telegram API credentials for user-agent client
TELEGRAM_API_ID = int(os.getenv("TELEGRAM_API_ID", "0"))
TELEGRAM_API_HASH = os.getenv("TELEGRAM_API_HASH", "")
TELEGRAM_SESSION_PATH = Path(os.getenv("TELEGRAM_SESSION_PATH", "jobstack.session"))

# Telegram Bot Token for aiogram
TELEGRAM_BOT_TOKEN = os.getenv("TELEGRAM_BOT_TOKEN", "")
