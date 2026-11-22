# jobstack

A personal job-search daemon for non-tech roles in tech/digital (marketing, product, content). It ingests raw ads from Telegram channels and HeadHunter search results, filters and normalizes them, scores relevance with an LLM, and delivers a daily digest via Telegram bot.

Strictly **single-user**: all user preferences, rubrics, channels, and run history live in a unified local SQLite store.

## Architecture

Flat package structure with zero CGO dependencies:

| File / Component | Role |
|---|---|
| `main.go` | Entrypoint, daemon lifecycle, and CLI utilities |
| `db.go` | Pure-Go SQLite persistence (`modernc.org/sqlite`), canonical schema |
| `model.go` | Domain models (`Job`, `RawAd`, `Digest`) |
| `llm.go` | LLM client (OpenAI-compatible or local `llama-server`), triage & scoring |
| `tg.go` | Telegram pipeline: MTProto channel ingest, scraping, filtering, and delivery |
| `hh.go` | HeadHunter pipeline: vacancy search, HTML parsing, applicant CV auto-raise |
| `digest.go` | Daily digest formatting, markdown splitting, and delivery |
| `cron.go` | 1-minute ticker scheduler with SQLite-persisted run history & catchup |
| `server.go` / `server/` | HTMX WebUI dashboard, digest reader, and settings |

## Quick Start

### 1. Requirements

- Local: Go 1.27+, [`task`](https://taskfile.dev).
- Remote host: Docker, SSH access (configured in `~/.ssh/config` as `server`).

### 2. Configuration

Copy `.env.example` to `.env` and set initial credentials:

```sh
cp .env.example .env
```

Key variables:
- `TG_API_ID` / `TG_API_HASH` — Telegram App API credentials (from https://my.telegram.org).
- `TELEGRAM_BOT_TOKEN` / `TELEGRAM_RECIPIENT` — Telegram Bot token and target chat ID for digests.
- `DEPLOY_HOST` — Remote host SSH alias (defaults to `server`).

Runtime settings (prompts, schedules, scoring rubrics, HH cookies) are configured directly in SQLite via the WebUI dashboard.

### 3. Task Commands

All development, testing, and deployment tasks use `task`:

```sh
task validate   # Run test suite and vet checks
task build      # Compile Linux AMD64 binary into bin/jobstack
task deploy     # Build and deploy binary to server container via SSH
task status     # Inspect remote container health and service logs
task db:backup  # Snapshot remote SQLite DB and backup to MEGA
```

### 4. CLI Utilities

Run inspection and reprocessing commands directly against the database:

```sh
jobstack -jobs 20              # Dump eligible jobs as JSON
jobstack -job <id>             # Show single job details
jobstack -last-digest          # Output last sent digest as JSON
jobstack -search-hh "product"  # Run live HeadHunter search
jobstack -channels             # List subscribed Telegram channels

# Reprocessing & Benchmarking
jobstack -reprocess-upcoming   # Live fetch + reprocess ads for the next digest
jobstack -reprocess-last-digest # Offline reprocess and re-send the last delivered digest
jobstack -reprocess-since "2026-10-14T00:00:00Z" # Offline reprocess window for benchmark runs
```
