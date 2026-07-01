# Architecture

## System overview

Jobstack is a single Python process: one asyncio event loop, multiple
concurrent tasks. No separate services, no message brokers, no distributed
components.

```
┌───────────────────────────────────────────────────────┐
│                   jobstack process                     │
│                                                        │
│  ┌────────────┐  ┌───────────┐  ┌──────────────────┐  │
│  │  Telethon  │  │  aiogram  │  │  FastAPI (WebUI)  │  │
│  │ (daemon)   │  │  (bot)    │  │  Jinja2 templates │  │
│  └─────┬──────┘  └─────┬─────┘  └────────┬──────────┘  │
│        │               │                 │              │
│  ┌─────▼───────────────▼─────────────────▼──────────┐  │
│  │         Scheduler (croniter asyncio loop)          │  │
│  │    Pipeline: fetch → filter → shortlist → digest   │  │
│  └──────────────────────┬────────────────────────────┘  │
│                         │                               │
│  ┌──────────────────────▼────────────────────────────┐  │
│  │            aiosqlite — one SQLite file             │  │
│  └────────────────────────────────────────────────────┘  │
└───────────────────────────────────────────────────────┘
```

## Source layout

```
src/
  telegram/     Telethon client, channel subscription sync
  bot/          aiogram handlers, FSM for user prefs, digest delivery
  hh/           HH.ru browser scraper (Playwright + cookie auth)
  agent/        LLM calls (3-stage pipeline prompts)
  digest/       Digest builder, deterministic validator
  server/       FastAPI routes, Jinja2 templates
  storage/      aiosqlite queries, migration runner
  scheduler/    croniter loop, pipeline orchestration
  settings.py   Bootstrap config (os.getenv)
  main.py       Entry point: starts all asyncio tasks
```

## User-facing surfaces

| Surface | Library | Who |
|---|---|---|
| Telegram bot | aiogram | End users: preferences, digest delivery |
| Admin WebUI | FastAPI + Jinja2 | Admin: global settings, channel list |
| Telegram channels | Telethon | System: reads job ads (not user-facing) |

## Settings split

| Type | Examples | Where managed |
|---|---|---|
| Bootstrap | DB path, bot token, Telethon API ID/hash | `.env` → `os.getenv` |
| Global | LLM endpoint, API keys, schedule, system prompts | DB → WebUI |
| User | Filter preferences, HH.ru auth cookies | DB → bot menu |

## Database schema (one SQLite file)

| Table | Purpose |
|---|---|
| `global_settings` | Key-value store for admin-managed config |
| `channels` | Telegram channels with domain folder assignment |
| `ads` | Pre-filtered global ad pool (post Stage 1) |
| `users` | Telegram user IDs, HH.ru auth, delivery schedule |
| `user_prefs` | Per-user filter prompt |
| `digests` | Per-user digest history |
| `pipeline_runs` | `last_run_at` + stats per stage |

## Telegram channel management

Channels are stored in DB with a `domain` field
(marketing / analytics / content / product / general).

The WebUI manages the list. Telethon organises the daemon account's
subscriptions into matching Telegram folders — one per domain. The folder
a message arrives from is its canonical `domain`, propagated into the `ads`
table and used for per-user filtering in Stage 2.

On startup (or when signalled by WebUI), Telethon reads the DB and
subscribes or unsubscribes the daemon account accordingly.

## LLM integration

All LLM calls use the `openai` SDK with a configurable `base_url` and
`api_key` in `global_settings`. Switching providers = two values in the WebUI.

## HH.ru integration

Playwright (Chromium, async) navigates HH.ru with per-user browser cookies
stored in the `users` table. The scraper searches for vacancies, collects
vacancy IDs, then fetches detail pages via `httpx` and parses JSON-LD.

Future features `hh_raise` (bump resume in search results) and `hh_refresh`
(maintain fresh cookies) also use the same Playwright session.

## Multi-user model

All DB tables are keyed by `user_id`. The global ad pool (`ads`) is shared;
Stages 2 and 3 run as separate asyncio tasks, one per user, after Stage 1
completes. Write contention is negligible at the target user scale.
