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
src/jobstack/
  telegram/     Telethon client and channel subscription sync
  headhunter/   Playwright browser automation with per-user sessions
  agent/        Batched LLM classification and repair calls
  digest/       Digest builder and validator
  bot/          User preferences and digest delivery
  server/       Operator WebUI routes and templates
  storage/      SQLite queries and migrations
  sql/          Schema migrations as plain .sql files
  settings.py   Bootstrap environment configuration
```

## User-facing surfaces

| Surface | Library | Who |
|---|---|---|
| Telegram bot | aiogram | End users: preferences, digest delivery |
| Admin WebUI | FastAPI + Jinja2 | Operator on the trusted home network |
| Telegram channels | Telethon | System: reads job ads (not user-facing) |

## Settings split

| Type | Examples | Where managed |
|---|---|---|
| Bootstrap | DB path, bot token, Telethon API ID/hash | `.env` → `os.getenv` |
| Global | LLM endpoint, API keys, collection schedule, prompts | DB → WebUI |
| User | Filters, delivery schedule, HH.ru session | DB → bot menu |

## Database schema (one SQLite file)

| Table | Scope | Purpose |
|---|---|---|
| `global_settings` | Global | Operator-managed config |
| `channels` | Global | Telegram sources and domain assignment |
| `ads` | Global | Structured, deduplicated ad pool |
| `users` | User | Telegram identity and status |
| `user_prefs` | User | Filters and generated-prompt inputs |
| `hh_sessions` | User | HH.ru browser session data |
| `digests` | User | Digest history |
| `pipeline_runs` | User | Checkpoint and stage statistics |
| `collection_runs` | Global | Telegram collection checkpoint |

## LLM integration

All LLM calls use the `openai` SDK with a configurable `base_url` and API key.
Inputs are split at 20 items or 40,000 characters and validated as structured
output. Source text is treated as untrusted data.

## HH.ru integration

Playwright (Chromium, async) navigates HH.ru with per-user browser sessions.
It searches for vacancies and collects vacancy IDs; `httpx` fetches public
detail pages for JSON-LD parsing. The HH API is not used.

Browser automation is limited to `hh_collection` (fetching job ads). Resume
raising and activity simulation were removed because they risked flagging the
user's HH account.

## Multi-User model

Jobstack is structurally multi-user but currently runs one user. User-owned config (HH sessions, queries) require `user_id`; Telegram channels, global settings, and the normalized ad pool are shared. Telegram collection and normalization are global and user-agnostic, using generic filters (removing promo, spam, non-jobs) to produce a shared ad pool for all users.
