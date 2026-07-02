"""Bootstrap configurations loaded from environment variables."""

from __future__ import annotations

import os
from pathlib import Path

from dotenv import load_dotenv

# Load .env file if present
load_dotenv()

# Data directory
DATA_DIR = Path(os.getenv("JOBSTACK_DATA_DIR", "."))

# Database path
db_env = os.getenv("DB_PATH")
DB_PATH = Path(db_env) if db_env else (DATA_DIR / "jobstack.db")

# Telegram API credentials for user-agent client
TELEGRAM_API_ID = int(os.getenv("TELEGRAM_API_ID") or os.getenv("TG_API_ID") or "0")
TELEGRAM_API_HASH = os.getenv("TELEGRAM_API_HASH") or os.getenv("TG_API_HASH") or ""

session_env = os.getenv("TELEGRAM_SESSION_PATH")
TELEGRAM_SESSION_PATH = (
    Path(session_env) if session_env else (DATA_DIR / "telegram.session")
)

# Telegram Bot Token for aiogram
TELEGRAM_BOT_TOKEN = os.getenv("TELEGRAM_BOT_TOKEN", "")

# Temporary tuning guard for live Telegram collection.
TELEGRAM_TEST_CHANNEL_LIMIT = int(os.getenv("TELEGRAM_TEST_CHANNEL_LIMIT", "20"))

# Provider-safe planning defaults; all can be overridden at deploy time.
LLM_CONTEXT_TOKENS = int(os.getenv("LLM_CONTEXT_TOKENS", "512000"))
LLM_CONTEXT_SAFETY_RATIO = float(os.getenv("LLM_CONTEXT_SAFETY_RATIO", "0.85"))
LLM_MAX_OUTPUT_TOKENS = int(os.getenv("LLM_MAX_OUTPUT_TOKENS", "16000"))
