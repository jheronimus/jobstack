# jobstack

A personal job-search daemon for non-tech roles in tech/digital (marketing, product, content). It ingests raw ads from Telegram and HH.ru, filters them, uses an LLM to evaluate relevance and accessibility, and delivers a clean daily digest via Telegram bot.

Strictly **single-user**: all user preferences, rubric, and channels live in a unified local SQLite store.

## Core Engineering Values

- **Clean idiomatic Go**: Go 1.27+, clear scopes, flat package structure.
- **Minimal dependencies**: Prefer Go standard library (`net/http`, `text/template`, `crypto/sha256`) and pure Go drivers (`modernc.org/sqlite` without CGO).
- **Tests first & implementation-independent**:
  - Tests verify observable behaviors and public contracts, not private internals.
  - In-memory SQLite instances (`:memory:`) for fast (<2s) deterministic runs.
- **HeadHunter Applicant Automation**: Ingestion parses public search HTML. Applicant resume raise (`hh_raise`) uses human session cookies without browser emulation.
- No fragile rules for parsing text, that's what we use the LLM engine for.

## Architecture

| File / Folder | Role |
|---|---|
| `main.go` | Application entrypoint |
| `cli.go` | CLI flag parsing and one-off execution |
| `daemon.go` | Daemon process lifecycle, HTTP server setup, and graceful shutdown |
| `webui.go` | WebUI dashboard, HTMX actions, and view models |
| `db.go` | Pure Go SQLite persistence, single canonical schema, zero runtime migrations |
| `model.go` | Core domain entities (`Job`, `RawAd`, `Digest`) |
| `llm.go` | LLM client, triage, digest splitting, and role/location classification |
| `tg.go` | Telegram MTProto client, auth flows, and channel administration |
| `tg_ingest.go` | Telegram channel post scraping, text normalization, and ingestion engine |
| `tg_deliver.go` | Telegram bot digest delivery client |
| `hh.go` | HeadHunter HTTP client, auth, and anti-bot rate-limiting |
| `hh_ingest.go` | HeadHunter vacancy search, JSON-LD parsing, and ingestion engine |
| `hh_raise.go` | HeadHunter applicant CV auto-raise pipeline |
| `digest.go` | Digest template formatting, markdown splitting, and delivery |
| `cron.go` | 1-minute ticker scheduler with SQLite-persisted run history & catchup |
| `server/` | Static assets and HTML templates (HTMX) |

## Directives & Gates

### DB Backup Directive
Run `task db:backup` (SQLite snapshot uploaded to MEGA — target configured in `deploy.cfg`) BEFORE:
- Any `jobstack fix` execution (`fix next-digest`, `fix last-digest`, `fix <n>`).
- Any schema or DDL modifications. After backup is verified, do not write migration code, change the DB in-place.
- Any manual SQL mutations (`UPDATE`, `DELETE`) or batch resets/reprocessing runs across historical ads and jobs.

### Validation gate
Before proposing commits or reporting tasks as done, always run:
```sh
mise install && mise exec -- task validate
```
Enforces `go mod tidy`, `gofmt`, `go vet`, `deadcode`, `golangci-lint` and `go test ./...`. Toolchain is pinned in `mise.toml` (same versions as CI).

### Document size limit
**No markdown file (`docs/*.md`, `AGENTS.md`) may exceed 5 KB.**

### Layout rules
- Root contains flat domain source files and their companion test files in `package main`.
- Only `server/` lives in a subfolder for templates and static HTMX assets.
