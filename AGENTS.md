# jobstack

A personal job-search daemon for non-tech roles in tech/digital
(marketing, product, content). It ingests raw ads from Telegram and
HH.ru, filters them, uses an LLM to score relevance against target
criteria, and delivers a clean daily digest via Telegram bot.

Strictly **single-user**: all user preferences, rubric, and channels
live in a unified local SQLite store.

## Core Engineering Values

- **Clean idiomatic Go**: Go 1.27, clear scopes, single responsibility per package.
- **Minimal dependencies**: Prefer Go standard library (`net/http`, `text/template`, `crypto/sha256`) and pure Go drivers (`modernc.org/sqlite` without CGO).
- **Tests first & implementation-independent**:
  - Tests verify observable behaviors and public contracts, not private internals.
  - Use `package foo_test`, `httptest.NewServer`, and in-memory SQLite instances.
  - Tests must remain fast (<2s full suite) and deterministic.
- **Human emulation**: External automation (e.g. HH auto-raise and refresh) must emulate natural user sessions with warmup trails, log-normal jitter, and realistic browser fingerprints.

## Architecture

| Package | Role |
|---|---|
| `internal/db` | Pure Go SQLite persistence (`raw`, `ads`, `digests`, `runs`, `settings`, `providers`) |
| `internal/fetch` | Raw ad ingestion (Telegram MTProto channels + HeadHunter search parser) |
| `internal/browse` | Headless browser automation (HH resume raise, activity refresh, session warmup) |
| `internal/filter` | Rule-based filtering, heuristic extraction (salary, mode), LLM normalization |
| `internal/rank` | Structured LLM relevance scoring using typed JSON prompts and provider fallback |
| `internal/digest` | Deterministic Telegram digest formatting using Go `text/template` and HTML parse mode |
| `internal/telegram` | Telegram Bot API delivery and command handling |
| `internal/server` | HTMX WebUI (conversational narrative dashboard + inline settings accordions) |
| `internal/cron` | 1-minute ticker background scheduler coordinating ingestion, raises, and digest delivery |

## Skills & Agent Workflows

Use specialized skills to drive quality and alignment:
- `/grill-me` — **Mandatory for new tasks & architectural changes**. Interview the user relentlessly to align on every branch of the decision tree before writing code.
- `/browse` — Use Playwright/browser tools to inspect and verify WebUI interfaces.
- `/improve-codebase-architecture` — Scan for refactoring and structural deepening opportunities.
- `/add-style` — Enforce and reconcile project coding conventions.

## Directives & Gates

### Validation gate
Before proposing commits or reporting tasks as done, always run:
```sh
just validate
```
Enforces `go test ./...` and `go vet ./...`. Wired locally to `pre-push` hook via `just init`.

### Document size limit
**No markdown file (`docs/*.md`, `AGENTS.md`) may exceed 5 KB.** If a document crosses that threshold, stop, notify the user, and plan a split before adding content.

### Layout rules
- `cmd/jobstack/` contains application entrypoint (`main.go`).
- `cmd/import-config/` contains settings migration CLI.
- `internal/` contains domain packages communicating via public APIs.
