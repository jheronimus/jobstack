# Jobstack Architectural Refactoring Plan

## 1. Goal & Rationale
Replace horizontal processing layers (`fetch`, `clean`, `rank`, `pipeline`, `scraper`) with deep vertical modules (`tg`, `hh`) that own the entire path of a vacancy from raw ingestion to clean, ranked entries in `jobs`.

Digest creation and delivery becomes the third scheduled job, reading directly from scored jobs in SQLite.

```
[TG Ingest] -> [tg Module: Scrape, Split, Extract, Dedupe, Rank] -> [Jobs DB]
[HH Search] -> [hh Module: Strip, Dedupe, Rank]                   -> [Jobs DB]
                                                                     |
                                                                     v
                                                            [digest Module]
```

## 2. Decisions Resolved via Grill-Me
1. **Raw Ads Persistence**: Every item touched is persisted in `ads` as the immutable anchor for recovery, audit, and exact-match deduplication.
2. **Deduplication Strategy**:
   - *Pre-LLM*: Fast skip on TG `(channel, msg_id)` or HH ID; purge/retry unfinished items; match incoming URLs against existing `extra_urls`.
   - *Post-Clean / Pre-Rank*: Fuzzy match on normalized `Title` + `Employer` against recent jobs. On match: append link to `extra_urls` and skip LLM ranking.
3. **Multi-Vacancy Digests**: 1 raw ad in Telegram decomposes into N candidate jobs in `jobs` referencing the same `ads_id`.
4. **LLM Boundary**: `internal/llm` provides typed domain methods (`ExtractJob`, `RankJob`). Neither `tg` nor `hh` crafts raw LLM prompts.
5. **Shared Model**: Pure entities (`Job`, `RawAd`, `Digest`) and normalization keys live in `internal/model` with zero dependencies.
6. **Unified Schedule & CLI**:
   - Scheduler tasks: `tg` (every 2h), `hh` (every 2h), `digest` (daily at 09:00), `hh_raise` (every 4h).
   - CLI flags: `-tg`, `-hh`, `-digest` (remove deprecated `-filter` and `-rank`).

## 3. Work Completed
- [x] **`internal/model`**: Created domain structs (`Job`, `RawAd`, `Digest`, `ScheduleItem`) and key helpers (`CleanTextKey`, `CleanEmployerKey`, `MatchEmployers`) with unit tests.
- [x] **`internal/db/types.go`**: Re-exported `model` types for backward compatibility.
- [x] **`internal/db/jobs.go`**: Added atomic `FindDuplicateJob`, `AttachDuplicateURL`, and `SaveRankedJob`.
- [x] **`internal/db/schema.go`**: Updated default schedule to `tg`, `hh`, `digest`, `hh_raise`.

## 4. Remaining Action Steps
1. **`internal/db/ads.go`**: Add `PurgeAd(ctx, id)` and `MarkAdProcessed(ctx, id)`.
2. **`internal/llm`**: Expose typed methods:
   - `ExtractJob(ctx, rawText string) (*ExtractedJob, error)`
   - `RankJob(ctx, rubric string, job model.Job) (*model.JobRanking, error)`
3. **Deepen `internal/tg`**:
   - Move `internal/scraper` into `internal/tg/scraper.go`.
   - Absorb multi-vacancy splitting into `internal/tg/digest_split.go`.
   - Orchestrate in `tg.go`: fetch → save raw ad → check duplicate → extract → rank → save job.
   - Keep bot delivery in `internal/tg/bot.go`.
4. **Deepen `internal/hh`**:
   - Orchestrate in `hh.go`: search → save raw ad → check duplicate → clean HTML → rank → save job.
5. **Update `internal/digest`**: Read `model.Job`, render template, send via `tg.BotClient`.
6. **Update `internal/cron` & `cmd/jobstack`**: Align dispatcher and CLI flags to `tg`, `hh`, `digest`.
7. **Delete obsolete packages**: Remove `pipeline`, `clean`, `rank`, `scraper`, `fetch`.
8. **Verify & Optimize**: Run `task validate` and perform final audit of `internal/llm`.
