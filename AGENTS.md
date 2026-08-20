# jobstack

A personal job-search daemon for non-tech roles in tech/digital
(marketing, product, content). It ingests raw ads from Telegram and
HH.ru, normalizes them, uses an LLM to score relevance against target
criteria, and delivers a clean daily digest via Telegram bot.

## Architecture at a glance

| Package | Role |
|---|---|
| `internal/store` | SQLite persistence (5 tables: `raw`, `ads`, `digests`, `runs`, `settings`) |
| `internal/fetch` | Raw ad ingestion (temporary Python DB importer, future Telegram & HH fetchers) |
| `internal/normalizer` | Rule-based filtering, heuristic extraction (salary, mode, contacts), SHA-256 fingerprinting |
| `internal/classifier` | Structured LLM relevance scoring using typed JSON prompts |
| `internal/digest` | Deterministic Telegram digest formatting using Go templates and linting |
| `internal/telegram` | Telegram Bot API delivery and command handling |
| `internal/server` | HTMX + Alpine.js WebUI (single-packet <14 KB limit) and REST endpoints |
| `internal/orchestrator`| Pipeline runner and ticker-based scheduler |

Jobstack is **strictly single-user**. All settings, user preferences, LLM rubric,
and channel sources live in a unified single-user configuration.

## Branches

- `go-rewrite` — active Go rewrite branch
- `main` — legacy Python baseline

## Agent directives

### Document size limit

**No markdown documentation file (e.g. .md files in docs/ or AGENTS.md) in this repo may exceed 5 KB.** If a markdown file crosses that
threshold, stop, notify the user, and plan a split before adding more content.

### Validation gate

Before proposing commits or reporting tasks as done, run the quality gate:

```sh
just validate
```

Enforced locally on `git push` via `scripts/hooks/pre-push` (wired by `just init`).

### Layout rules

- `cmd/jobstack/` contains application entrypoint (`main.go`).
- `internal/` contains single-responsibility domain packages.
- All packages rely on the Go standard library wherever possible.
- Pure Go SQLite driver (`modernc.org/sqlite`) without CGO dependencies.
