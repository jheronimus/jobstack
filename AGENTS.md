# jobstack

A personal job-search daemon for non-tech roles in tech/digital (marketing, product, content). It ingests raw ads from Telegram and HH.ru, filters them, uses an LLM to evaluate relevance and accessibility, and delivers a clean daily digest via Telegram bot.

Strictly **single-user**: all user preferences, rubric, and channels live in a unified local SQLite store.

## Core Engineering Values

- **Clean idiomatic Go**: Go 1.27+, clear scopes, flat package structure.
- **Minimal dependencies**: Prefer Go standard library (`net/http`, `text/template`, `crypto/sha256`) and pure Go drivers (`modernc.org/sqlite` without CGO).
- **Tests first & implementation-independent**:
  - Each source file has exactly one companion test file (`foo.go` -> `foo_test.go`).
  - Tests verify observable behaviors and public contracts, not private internals.
  - In-memory SQLite instances (`:memory:`) for fast (<2s) deterministic runs.
- **HeadHunter Applicant Automation**: Ingestion parses public search HTML. Applicant resume raise (`hh_raise`) uses human session cookies without browser emulation.
- No fragile rules for parsing text, that's what we use the LLM engine for.

## Architecture

| File / Folder | Role |
|---|---|
| `main.go` | Entrypoint, CLI tools (`-jobs`, `-job`, `-last-digest`, `-search-hh`) & daemon lifecycle |
| `db.go` | Pure Go SQLite persistence, single canonical schema, zero runtime migrations |
| `model.go` | Core domain entities (`Job`, `RawAd`, `DigestItem`) |
| `llm.go` | LLM client, triage, digest splitting, and role/location classification |
| `tg.go` | Full Telegram pipeline: channel ingestion, scraping, filtering, and bot delivery |
| `hh.go` | HeadHunter pipeline: search, HTML cleaning, and CV auto-raise |
| `digest.go` | Digest template formatting, markdown splitting, and delivery |
| `cron.go` | 1-minute ticker scheduler with SQLite-persisted run history & catchup |
| `server/` | WebUI dashboard, digest reader, scheduler controls, and settings (HTMX) |

## Directives & Gates

### DB Backup Directive
Run `task db:backup` (`mega-put` to MEGA `/jobstack-db`) BEFORE:
- Any schema or DDL modifications. After backup is verified, do not write migration code, change the DB in-place.
- Any manual SQL mutations (`UPDATE`, `DELETE`) or batch resets/reprocessing runs across historical ads and jobs.

### Validation gate
Before proposing commits or reporting tasks as done, always run:
```sh
task validate
```
Enforces `go test ./...` and `go vet ./...`.

### Document size limit
**No markdown file (`docs/*.md`, `AGENTS.md`) may exceed 5 KB.**

### Layout rules
- Root contains flat domain source files and their companion test files in `package main`.
- Only `server/` lives in a subfolder for templates and static HTMX assets.
