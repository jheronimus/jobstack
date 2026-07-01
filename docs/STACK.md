# Technology Stack

Libraries selected for the jobstack rewrite. Each must earn its place by
replacing more code than it adds. When two options are equivalent, the
lighter one wins.

---

## Core runtime

| Library | Role |
|---|---|
| Python ≥ 3.12 | Runtime |
| `asyncio` (stdlib) | Concurrency: single process, multiple tasks |

## Telegram

| Library | Role |
|---|---|
| `telethon` | MTProto user-account client — monitors channels, syncs subscriptions |
| `aiogram` | Bot framework — user menu, FSM preferences flow, digest delivery |

## Data collection

| Library | Role |
|---|---|
| `playwright` (Chromium) | HH.ru search and cookie-backed browser automation |
| `httpx` | Fetch public HH.ru detail pages for JSON-LD parsing |

The HH API is not used. Playwright is intentionally retained because browser
automation is a near-term product requirement, not speculative scale work.

## LLM

| Library | Role |
|---|---|
| `openai` | OpenAI-compatible SDK — all LLM calls via configurable `base_url` |

Supported endpoints: OpenCode Go/Zen, Ollama Cloud, NVIDIA NIM, local
Ollama / llama.cpp. No provider lock-in.

## Web UI (admin)

The operator-only WebUI is hosted on the trusted home network and is never
exposed directly to the public Internet.

| Library | Role |
|---|---|
| `fastapi` | HTTP server — admin panel routes |
| `uvicorn[standard]` | ASGI server |
| `jinja2` | HTML template engine |
| `python-multipart` | Form parsing |

## Storage

| Library | Role |
|---|---|
| `aiosqlite` | Async SQLite access — runtime queries |
| `yoyo-migrations` | Schema management — plain `.sql` migration files |

## Scheduling

| Library | Role |
|---|---|
| `croniter` | Cron expression parsing — next-run calculation |

No scheduling framework. Logic: asyncio loop + `croniter`, ~20 lines.
Missed-run recovery: compare `last_run_at` (DB) to next due time on startup.

## Observability

| Library | Role |
|---|---|
| `structlog` | Structured logging with asyncio context binding |

## Data validation

| Library | Role |
|---|---|
| `pydantic` | Internal data models — declared as a direct dependency |

## Configuration

No config framework. Bootstrap values (DB path, Telethon API credentials,
bot token) loaded via `os.getenv`. All other settings live in DB:

- **Global** — LLM endpoint, API keys, schedule, system prompts — WebUI.
- **User** — filter preferences, schedule, HH.ru session — bot menu.
