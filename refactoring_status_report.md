# Jobstack Refactoring Status Report

## 1. Context & Origin

Refactor started in **Antigravity IDE** session [`1c940e4e`](conversation://1c940e4e-5158-42e3-a775-5374038fa401) on Nov 10, 2026 to simplify `jobstack`: shifting from numeric scores to strict role/location classification, eliminating startup DB migrations in favor of in-place modifications backed up to MEGA, and flattening the architecture into `package main` in root.

Prior sessions:
- [`3f142a46`](conversation://3f142a46-aaa5-48ce-92c4-cd90b9376d9d), [`930eda32`](conversation://930eda32-f4de-4993-885d-28a6bfc34cd1), [`646e2c77`](conversation://646e2c77-a713-4fec-b0ee-6a358f8ee2fc): Initial discovery.
- [`e557aa4f`](conversation://e557aa4f-aa80-4a78-b304-8eded3fb221e): Produced baseline status report.
- [`37eb42c6`](conversation://37eb42c6-6473-427e-a993-78511cd74a6a): Validated build, resolved Go package boundaries, mapped legacy-to-root API transitions, designed CLI flags.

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
| **Backup Directive** | [Taskfile.yml](file:///Users/user/Projects/jobstack/Taskfile.yml), [AGENTS.md](file:///Users/user/Projects/jobstack/AGENTS.md) | **Done** | `task db:backup` implemented |
| **Domain Model** | [model.go](file:///Users/user/Projects/jobstack/model.go), [model_test.go](file:///Users/user/Projects/jobstack/model_test.go) | **Done** | Geo eligibility rules & models complete |
| **SQLite Layer** | [db.go](file:///Users/user/Projects/jobstack/db.go), [db_test.go](file:///Users/user/Projects/jobstack/db_test.go) | **Done** | Canonical schema, WAL mode, migrations removed |
| **LLM Classification** | [llm.go](file:///Users/user/Projects/jobstack/llm.go), [llm_test.go](file:///Users/user/Projects/jobstack/llm_test.go) | **Done** | Role + geo classification prompts |
| **Digest Formatting** | [digest.go](file:///Users/user/Projects/jobstack/digest.go), [digest_test.go](file:///Users/user/Projects/jobstack/digest_test.go) | **Done** | Score-free template & Telegram splitting |
| **HeadHunter Pipeline** | [hh.go](file:///Users/user/Projects/jobstack/hh.go), [hh_test.go](file:///Users/user/Projects/jobstack/hh_test.go) | **Done** | Search scraper, HTML cleaner, CV raise |
| **Telegram Pipeline** | `tg.go`, `tg_test.go` | **Pending** | Consolidates gotd client, filter, scraper, engine |
| **Cron Scheduler** | `cron.go`, `cron_test.go` | **Pending** | 1-min ticker, catchup delivery, dispatcher |
| **WebUI Server** | `server.go`, `server_test.go`, `./server/` | **Pending** | Embeds `./server/{templates,static}`, drops Swiper |
| **CLI & Entrypoint** | `main.go`, `main_test.go` | **Pending** | CLI flags & daemon runner |
| **Cleanup & Cutover** | Remove `internal/` | **Pending** | Delete obsolete `internal/` and run `task validate` |

---

## 4. Key Implementation Details

- **`tg.go`**: Reuses `HealthStatus` from `llm.go`. Uses `ExtractJob` + `EvaluateJob` + `st.SaveJob`.
- **`cron.go`**: Directly uses root `HHEngine`, `TGEngine`, `BuildAndDeliver`.
- **`server.go`**: Drops `/swiper*`, `swiper.html`, `swiper.css`, `swiper.js`. Replaces scores with geo badges.
- **`main.go`**: Implements `-jobs [limit]`, `-job <id>`, `-last-digest`, `-search-hh <query>`.

---

## 5. Next Steps

1. **Write `tg.go` & `tg_test.go`**: Port client, filter, scraper, engine to `package main`.
2. **Write `cron.go` & `cron_test.go`**: Port scheduler and dispatcher to `package main`.
3. **Move assets to `./server` & write `server.go` + `server_test.go`**: Purge Swiper.
4. **Update `main.go` & `main_test.go`**: Implement CLI flags and daemon startup.
5. **Delete `internal/` & run `task validate`**.
