# Pipeline

## Problem

Fragmented pipeline abstractions waste LLM tokens, repeat system prompts on micro-batches,
fail to unfurl external links from Telegram, produce cross-channel duplicates, and dump massive
unformatted HTML descriptions into HeadHunter jobs.

## Solution

Jobstack executes an optimized 5-stage pipeline orchestrated by the background scheduler:

```
[ Telegram / HH ]
       │ (1. Fetch)
       ▼
   ┌───────┐
   │  ads  │ (Raw Payloads & Fingerprints)
   └───┬───┘
       │ (2. Unfurl External Links + Deterministic Filter)
       ▼
   ┌───────┐
   │ Norm  │ (HH HTML Bullet Extractor + TG Batched LLM Normalization)
   └───┬───┘
       │ (3. Pre-Ranking Deduplication & Source Merge)
       ▼
   ┌───────┐
   │ jobs  │ (Unique Structured Vacancies, Body <= 500 chars)
   └───┬───┘
       │ (4. Batched LLM Ranking)
       ▼
 [ Scored Matches ]
       │ (5. Rendering)
       ▼
 ┌───────────┐
 │ Delivery  │ (Daily Telegram Digest + Swiper WebUI)
 └───────────┘
```

### Stage 1: Ingestion
- Ingests raw posts from Telegram channels and HeadHunter search queries.
- Computes SHA-256 fingerprint of cleaned raw text for exact repost deduplication.
- Inserts new rows into `ads` table (`ON CONFLICT(id) DO NOTHING`).

### Stage 2: Link Unfurling & Normalization
- Unfurls external vacancy URLs (Notion, Habr, Telegraph, company ATS) from Telegram posts using fast HTTP GET with fallback to headless Chromium.
- For HeadHunter postings: extracts structured bullets (duties & requirements <= 500 chars) directly from JSON-LD / HTML without LLM tokens.
- For Telegram ads: processes valid ads in batches of 6–8 items per prompt, reducing prompt repetition overhead by ~75%.
- Persists structured records into `jobs`.

### Stage 3: Deduplication & Merge
- Before ranking, checks normalized `(Title, Employer)` across a 14-day window.
- When duplicates are found (cross-channel posts or multiple regional HH IDs for the same role):
  - Retains the primary/scored job.
  - Merges external links into `extra_urls`.
  - Deletes redundant duplicate records from `jobs`.

### Stage 4: Ranking
- Evaluates only unique, unranked jobs in batches of 6–8.
- Because descriptions are strictly compact (<= 500 chars), prompt size remains small and predictable.
- Persists numerical score and fit rationale.

### Stage 5: Delivery & Swiper
- Renders scored jobs (score >= 70%) into the daily Telegram digest with clickable source links.
- Serves both Telegram and HeadHunter jobs in the Swiper WebUI.
