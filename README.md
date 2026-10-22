# jobstack

A personal job-search daemon for non-tech roles in tech/digital (marketing, product, content). It ingests raw ads from Telegram channels and HeadHunter search results, filters and normalizes them, scores relevance with a local LLM, and delivers a daily HTML digest via Telegram bot.

Strictly **single-user**: all user preferences, rubrics, and channels live in a unified local SQLite store.

## Architecture

- **`internal/model`**: Pure domain entities (`Job`, `RawAd`, `Digest`) and string key sanitizers.
- **`internal/db`**: SQLite persistence, duplicate queries, and atomic state transitions.
- **`internal/llm`**: Local LLM gateway, decision triage, structured job extraction, and relevance scoring.
- **`internal/tg`**: Full Telegram vertical pipeline: MTProto channel ingest, link scraping, digest decomposition, deduplication, LLM ranking, and bot delivery.
- **`internal/hh`**: Full HeadHunter vertical pipeline: vacancy search, HTML cleaning, deduplication, LLM ranking, and resume auto-raise.
- **`internal/digest`**: Daily digest formatting and delivery (`text/template` + HTML parse mode).
- **`internal/cron`**: Background ticker scheduler and unified task dispatcher (`tg`, `hh`, `digest`, `hh_raise`).
- **`internal/server`**: HTMX WebUI dashboard and settings controls at `http://localhost:8000`.
- **`internal/swiper`**: Tinder-style swipe interface (`/swiper`) recording human verdicts.
- **`internal/mcp`**: Model Context Protocol server over JSON-RPC 2.0 stdio for AI agent workflows.

## Quick Start

### 1. Requirements

- Local: Go 1.27, `task`.
- Remote host: Docker, SSH access (alias in `~/.ssh/config`).

### 2. Configuration

Set deployment variables in `deploy.cfg`:
- `DEPLOY_REMOTE` — SSH host alias (`devbox` / `server`)
- `TG_API_ID` / `TG_API_HASH` — Telegram App API credentials
- `TELEGRAM_BOT_TOKEN` / `TELEGRAM_RECIPIENT` — Telegram Bot token and target chat ID
- `AI_ENDPOINT` — Local `llama-server` endpoint (default `http://127.0.0.1:8081`)

### 3. Deploy & Operate

All deployment and maintenance tasks use `task`:

```sh
# Local operations
task validate       # Run full quality gate (tests + vet)
task build          # Build binary to bin/jobstack
task test           # Run test suite

# Remote server (server.local)
task remote-update  # Cross-compile for Linux AMD64 and restart daemon
task remote-status  # Check remote container and process status
task remote-logs    # Tail live remote logs
```

Detailed ADRs and domain designs are documented in `docs/adr/`.
