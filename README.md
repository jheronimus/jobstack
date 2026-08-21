# jobstack

A personal job-search daemon for non-tech roles in tech/digital (marketing, product, content). It ingests raw ads from Telegram channels and HeadHunter search results, filters and normalizes them, scores relevance with an LLM, and delivers a daily HTML digest via Telegram bot.

Strictly **single-user**: all user preferences, rubrics, and channels live in a unified local SQLite store.

## Architecture

- **Ingestion**: Telegram MTProto user client (`gotd/td`) + HeadHunter search scraper.
- **Automation**: HeadHunter resume auto-raise and applicant activity refresh via Google `chrome-headless-shell` (`chromedp`).
- **Processing**: Rule-based deduplication/filtering + OpenAI-compatible LLM scoring and fallback.
- **Delivery**: Telegram Bot API digest formatting (`text/template` + HTML parse mode).
- **WebUI**: HTMX narrative dashboard with inline settings accordions at `http://localhost:8000`.

## Quick Start

### 1. Requirements

- Local: `mise` (Go 1.27), `just`.
- Remote host: Docker, SSH access (alias in `~/.ssh/config`).

### 2. Configuration

Copy sample config:
```sh
cp deploy_sample.cfg deploy.cfg
```

Set deployment and service variables in `deploy.cfg`:
- `DEPLOY_REMOTE` — SSH host alias
- `DEPLOY_IMAGE` — GHCR image (e.g. `ghcr.io/jheronimus/jobstack:latest`)
- `TG_API_ID` / `TG_API_HASH` — Telegram App API credentials
- `TELEGRAM_BOT_TOKEN` / `TELEGRAM_RECIPIENT` — Telegram Bot token and target chat ID
- `AI_ENDPOINT` / `AI_MODEL` / `AI_API_KEY` — Primary OpenAI-compatible AI provider

### 3. Deploy & Operate

All deployment and maintenance tasks use `just`:

```sh
just update    # Pull latest container image and restart on remote host
just status    # Check container status and DB stats on remote host
just logs      # Tail live container logs
just shell     # Open interactive shell in running container
```

## Development

```sh
just init      # Configure pre-push git hook
just test      # Run test suite
just lint      # Run go vet
just validate  # Run full quality gate (tests + vet)
just build     # Build binary to bin/jobstack
```

Detailed ADRs and domain design are documented in `docs/adr/`.

