# Codebase Review: Architecture & Complexity Analysis

This review examines structural patterns, abstraction layers, and consolidation opportunities in `jobstack` (~12,200 LOC Go), following the evolution from horizontal layers to vertical packages.

---

## 1. Executive Summary

`jobstack` is a well-crafted personal job-search daemon ingesting vacancies from Telegram and HeadHunter, scoring them via local LLM, and presenting results through an HTMX dashboard and Telegram digest.

The codebase successfully completed a major refactoring (documented in `REFACTOR.MD`) that eliminated horizontal layer clutter (`clean`, `rank`, `scraper`, `fetch`, `pipeline`) in favor of vertical source packages (`tg`, `hh`). However, secondary abstraction layers and transition shims remain:

1. **Type Alias Shim (`internal/db/types.go` & `internal/model`)**: A dual-package type aliasing shim created during the refactor that splits entity definitions from their primary database store.
2. **Redundant Mini-Domain Package (`internal/swiper`)**: An isolated 150-line package with a 6-method interface and redundant struct (`Card`) serving only a single HTTP endpoint.
3. **Database File Sprawl (`internal/db/` across 10 files)**: Heavy horizontal splitting for a small single-user SQLite database with ~6 tables, including several sub-60-line files.
4. **Coordination Wrapping (`internal/cron/dispatcher.go`)**: A 240-line dispatch wrapper carrying legacy no-op aliases (`TaskFilter`, `TaskRank`).
5. **View-Model Presentation Bloat (`internal/server/viewmodel.go`, 549 LOC)**: A 40+ field struct manually pre-formatting CSS badge classes and string flags in Go rather than in templates.

---

## 2. Key Findings & Anti-Patterns

### 2.1 The Type Alias Shim (`internal/db/types.go`)
- **Symptom**: `internal/db/types.go` (26 LOC) exists solely to alias `model` structs:
  ```go
  type (
      RawAd              = model.RawAd
      Job                = model.Job
      JobRanking         = model.JobRanking
      LeaderboardVerdict = model.LeaderboardVerdict
      BugReport          = model.BugReport
      Digest             = model.Digest
      ScheduleItem       = model.ScheduleItem
  )
  ```
- **Friction**: Callers throughout the codebase arbitrarily import either `internal/model` or `internal/db` for identical types. URL formatters (`FormatTGURL`, `FormatHHURL`) are duplicated as forwarding wrappers.
- **Resolution**: Either keep entities purely in `internal/model` and update callers to import `model` directly, or merge domain entities into `internal/db` (since `jobstack` is strictly single-user and local SQLite-centric).

### 2.2 The Redundant `internal/swiper` Package
- **Symptom**: `internal/swiper` (156 LOC) defines an abstract `Store` interface with 6 methods, plus `Card`, `Deck`, and `Swiper` structs.
- **Friction**:
  - Only one consumer exists: `internal/server/swiper.go`.
  - `swiper.Card` mirrors `model.Job` and `db.CandidateJob`, resulting in three separate struct representations of a job vacancy across the codebase.
- **Resolution**: Inline the swiper logic into `internal/server/swiper.go` or `internal/db`. Query `CandidateJob` directly from the store, eliminating an entire package and interface mock overhead.

### 2.3 Over-Fragmented Database Layer (`internal/db/`)
- **Symptom**: A single SQLite database is split across 10 Go files:
  - `channels.go` (46 LOC)
  - `settings.go` (58 LOC)
  - `types.go` (26 LOC)
  - `schedule.go` (129 LOC)
  - `store.go`, `schema.go`, `jobs.go`, `ads.go`, `digests.go`, `leaderboard.go`
- **Friction**: Navigating basic queries requires hopping across 10 files. Simple operations (e.g. settings key-value retrieval) have their own dedicated files.
- **Resolution**: Consolidate into 3 logical files:
  - `store.go`: Connection lifecycle, schema migration, settings, and schedule.
  - `jobs.go`: Ingestion (`ads`), deduplication, ranking, and vacancy queries (`jobs`, `channels`).
  - `feedback.go`: User interactions (`leaderboard`, `digests`, `bugs`).

### 2.4 Lingering Deprecated Aliases in `internal/cron/dispatcher.go`
- **Symptom**: `dispatcher.go` defines and maintains routing for deprecated tasks (`TaskFilter`, `TaskRank`, `TaskFetchTelegram`, `TaskFetchHeadHunter`).
- **Friction**: Adds dead weight and branches for pipelines that were consolidated into `tg` and `hh`.
- **Resolution**: Strip legacy task constants. Keep dispatcher strictly focused on the active 4 jobs: `tg`, `hh`, `digest`, `hh_raise`.

### 2.5 View-Model Presentation Bloat (`internal/server/viewmodel.go`)
- **Symptom**: `ReportViewData` contains 45+ fields. The Go handler precomputes CSS badge classes (`AIStatusBadgeClass = "badge-success"`, `TelegramProxyBadgeClass = "badge-warning"`) and formatted time deltas.
- **Friction**: UI styling decisions leak into Go struct definitions. Changing a badge color in HTML templates requires editing Go viewmodel code.
- **Resolution**: Let Go provide raw domain status enums/booleans, and let HTML/Go templates determine styling classes.

---

## 3. Recommended Phased Action Plan

### Phase 1: Strip Shims & Legacy Weight (Low Risk)
- Remove `internal/db/types.go` and standardize on `internal/model` imports across all packages.
- Purge deprecated task constants and branches (`filter`, `rank`, `fetch_*`) from `dispatcher.go` and `main.go`.

### Phase 2: Absorb `internal/swiper` into `internal/server` (Low Risk)
- Move `Card` and deck retrieval into `internal/server/swiper.go`.
- Call `db.Store` directly, deleting `internal/swiper` and its abstract interface.

### Phase 3: Consolidate Database Package (Medium Risk)
- Merge 10 small files in `internal/db` down to 3 (`store.go`, `jobs.go`, `feedback.go`).
- Streamline repetitive single-row query helpers.
- Run `task validate` to guarantee schema and query compatibility.
