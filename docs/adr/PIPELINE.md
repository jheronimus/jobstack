# Pipeline

## Problem

Fragmented pipeline abstractions waste LLM tokens, repeat system prompts on micro-batches,
leave network requests scattered across stages, produce cross-channel duplicates, and dump massive
unformatted descriptions into jobs.

## Solution

Jobstack executes an optimized 5-stage pipeline orchestrated by a unified background dispatcher:

```
[ Telegram / HH ]
       │ (1. Fetch: Ingest & Unfurl Links)
       ▼
   ┌───────┐
   │  ads  │ (Raw Payloads & Fingerprints)
   └───┬───┘
       │ (2. Clean: 100% Offline Normalization)
       ▼
   ┌───────┐
   │ jobs  │ (Unique Structured Vacancies, Body <= 500 chars)
       └───┬───┘
       │ (3. Pre-Ranking Deduplication & Source Merge)
       │ (4. Offline LLM Ranking)
       ▼
 [ Scored Matches ]
       │ (5. Delivery)
       ▼
 ┌───────────┐
 │ Telegram  │ (Daily HTML Telegram Digest + Swiper WebUI)
 └───────────┘
```

### Stage 1: Ingestion & Enrichment (`internal/fetch`)
- Ingests raw posts from Telegram channels (`fetch/telegram`) and HeadHunter search queries (`fetch/hh`).
- Computes SHA-256 fingerprint of cleaned raw text for exact repost deduplication.
- Intercepts HeadHunter links in Telegram posts and unfurls short external vacancy URLs (Notion, Habr, Telegraph, ATS) via headless Chromium / HTTP.
- All network requests are strictly confined to this stage.
- Inserts new rows into `ads` table (`ON CONFLICT(id) DO NOTHING`).

### Stage 2: Clean (`internal/clean`)
- Strictly 100% offline: reads `ads`, invokes local LLM server, and writes `jobs`.
- For HeadHunter postings: extracts clean bullet points (duties & requirements <= 500 chars) directly from payload JSON without LLM calls.
- For Telegram ads: runs deterministic drop rules (resumes, spam, events), fast System 1 triage (Laya NLI), and System 2 schema normalization (Qwen3.5 0.8B).
- Persists structured records into `jobs`.

### Stage 3: Deduplication & Merge (`internal/db`)
- Before ranking, checks normalized `(Title, Employer)` across a 14-day window.
- When duplicates are found (cross-channel posts or multiple regional HH IDs for the same role):
  - Retains the primary job.
  - Merges external links into `extra_urls`.
  - Deletes redundant duplicate records from `jobs`.

### Stage 4: Ranking (`internal/rank`)
- Evaluates only unique, unranked jobs against target criteria and disqualifiers using System 2 LLM scoring.
- Prompt size is compact and predictable because descriptions are pre-cleaned (<= 500 chars).
- Persists numerical score and fit rationale.

### Stage 5: Delivery & Swiper (`internal/digest`, `internal/telegram`, `internal/swiper`)
- Renders scored jobs (score >= 70%) into the daily Telegram digest with clickable source links.
- Serves candidate jobs in the Swiper WebUI card deck.

### Unified Dispatcher (`internal/cron`)
- Background scheduler, WebUI on-demand triggers, and CLI commands all delegate to `cron.Dispatcher`.
- Guarantees per-task mutual exclusion (`ErrTaskAlreadyRunning`) to prevent concurrency races.
