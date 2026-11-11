# Jobstack Refactoring Status Report

## 1. Context & Origin

Refactoring initiated on Nov 10, 2026 to simplify `jobstack`: shifting from numeric scores to strict role/location classification, eliminating startup DB migrations in favor of in-place modifications backed up to MEGA, and flattening the architecture into `package main` in root.

---

## 2. Refactoring Scope & Decisions

1. **DB Safety & Zero Migrations**:
   - Runtime migrations removed; SQLite runs against canonical schema in `db.go`.
   - Schema modifications strictly manual after `task db:backup` (`mega-put` to MEGA).
2. **Strict Geo & Role Classification (Score Removed)**:
   - Replaced numeric score weighting (`Score`, `FitScore`).
   - Triage uses structured fields: `country`, `town`, `work_mode` (`"remote"`, `"hybrid"`, `"on-site"`), `is_target_role`, `is_engineering`, `is_entry_level`.
   - Eligibility rule: Foreign jobs dropped. Russia: remote allowed anywhere; on-site/hybrid allowed only in Moscow.
3. **Radical Flattening & Package Architecture**:
   - Flat domain files in `package main` in root (`db.go`, `model.go`, `llm.go`, `digest.go`, `hh.go`, `tg.go`, `cron.go`, `server.go`, `main.go`).
   - 1:1 file-to-test mapping (`foo.go` -> `foo_test.go`).
   - `server/` subfolder strictly holds assets (`templates/`, `static/`) embedded into `server.go`.
4. **Drop Swiper & MCP Server**:
   - `internal/mcp` removed; Swiper WebUI endpoints, scripts, and templates purged.
   - AI data access replaced by direct CLI flags (`-jobs`, `-job`, `-last-digest`, `-search-hh`).
5. **Validation Gate**:
   - Enforce `task validate` (`go test ./...` and `go vet ./...`) before any commit.

---

## 3. Work Breakdown & Status Matrix

| Component | Target File | Status | Notes |
|---|---|---|---|
| **Backup Directive** | [Taskfile.yml](file:///home/user/projects/jobstack/Taskfile.yml), [AGENTS.md](file:///home/user/projects/jobstack/AGENTS.md) | **Done** | `task db:backup` implemented |
| **Domain Model** | [model.go](file:///home/user/projects/jobstack/model.go), [model_test.go](file:///home/user/projects/jobstack/model_test.go) | **Done** | Geo eligibility rules & models complete |
| **SQLite Layer** | [db.go](file:///home/user/projects/jobstack/db.go), [db_test.go](file:///home/user/projects/jobstack/db_test.go) | **Done** | Canonical schema, WAL mode, migrations removed |
| **LLM Classification** | [llm.go](file:///home/user/projects/jobstack/llm.go), [llm_test.go](file:///home/user/projects/jobstack/llm_test.go) | **Done** | Role + geo classification prompts |
| **Digest Formatting** | [digest.go](file:///home/user/projects/jobstack/digest.go), [digest_test.go](file:///home/user/projects/jobstack/digest_test.go) | **Done** | Score-free template & Telegram splitting |
| **HeadHunter Pipeline** | [hh.go](file:///home/user/projects/jobstack/hh.go), [hh_test.go](file:///home/user/projects/jobstack/hh_test.go) | **Done** | Search scraper, HTML cleaner, CV raise |
| **Telegram Pipeline** | [tg.go](file:///home/user/projects/jobstack/tg.go), [tg_test.go](file:///home/user/projects/jobstack/tg_test.go) | **Done** | MTProto gotd client, filter, scraper, TGEngine |
| **Cron Scheduler** | [cron.go](file:///home/user/projects/jobstack/cron.go), [cron_test.go](file:///home/user/projects/jobstack/cron_test.go) | **Done** | 1-min ticker, catchup delivery, dispatcher |
| **WebUI Server** | [server.go](file:///home/user/projects/jobstack/server.go), [server_test.go](file:///home/user/projects/jobstack/server_test.go), `./server/` | **Done** | Embeds `./server/{templates,static}`, purged Swiper |
| **CLI & Entrypoint** | [main.go](file:///home/user/projects/jobstack/main.go), [main_test.go](file:///home/user/projects/jobstack/main_test.go) | **Done** | CLI flags (`-jobs`, `-job`, `-last-digest`, `-search-hh`) & daemon runner |
| **Cleanup & Cutover** | Remove `internal/` | **Done** | Purged `internal/`, all tests & vetting passing via `task validate` |

---

## 4. Key Implementation Details

- **`tg.go`**: Reuses `HealthStatus` from `llm.go`. Uses `ExtractJob` + `EvaluateJob` + `st.SaveJob`. Fixed session fallback to prevent test hangs.
- **`cron.go`**: Directly uses root `HHEngine`, `TGEngine`, `BuildAndDeliver`.
- **`server.go`**: Dropped `/swiper*`, `swiper.html`, `swiper.css`, `swiper.js`. Replaced scores with geo badges in `index.html`.
- **`main.go`**: Implements `-jobs [limit]`, `-job <id>`, `-last-digest`, `-search-hh <query>`.

---

## 5. Verification & Status

All components ported to `package main` with 1:1 test coverage. Legacy `internal/` package purged.
`task validate` (`go test ./...` and `go vet ./...`) and `task build` pass completely.
Refactor status: **COMPLETE**.
