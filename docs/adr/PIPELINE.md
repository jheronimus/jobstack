# Vertical Pipeline Architecture

## Problem

Horizontal pipeline abstractions (`fetch → clean → rank → digest`) forced dissimilar sources into a shared staged queue. This introduced unnecessary intermediate DB states, fragmented error recovery, scattered deduplication logic, and required complex multi-step orchestration for simple ad lifecycles.

## Solution

Jobstack uses deep, source-specific vertical modules (`tg`, `hh`) that orchestrate the full path of a vacancy from ingestion to a clean, scored entry in the `jobs` table.

The background scheduler coordinates only **three core tasks** (plus resume bump):

```
[ Telegram ]  ──>  tg.Engine:  Ingest → Filter/Scrape → Split → Extract → Dedupe → Rank  ──>  [ jobs ]
[ HeadHunter] ──>  hh.Engine:  Search → Strip HTML → Dedupe → Rank                     ──>  [ jobs ]
                                                                                              │
                                                                                              ▼
                                                                                     digest.BuildAndDeliver
```

### 1. Telegram Pipeline (`internal/tg`)
- **Ingestion**: Reads posts via user MTProto session (`gotd/td`) and writes raw payloads to `ads` table.
- **Pre-LLM Recovery & Deduplication**:
  - Drops known spam/resumes using regex (`ShouldDrop`).
  - Purges incomplete/interrupted ads and retries cleanly.
  - Matches external URLs against existing jobs to prevent duplicate LLM calls.
- **Link Scraping**: Unfurls short posts containing links (Notion, Telegra.ph, Habr) via `ScrapeWebText`.
- **Digest Splitting**: Multi-vacancy roundups are decomposed via `llm.SplitDigest` into distinct candidate vacancies referencing the parent ad ID (`tg:channel:msg#idx`).
- **Extraction & Normalization**: `llm.ExtractJob` converts unstructured text into typed fields (`title`, `company`, `work_mode`, `summary`).
- **Duplicate Check**: Matches normalized `(Title, Employer)` against recent jobs. On match: appends link to `extra_urls` and skips LLM ranking.
- **LLM Ranking & Persistence**: Scores role relevance against user rubric via `llm.RankJob` and commits directly to `jobs`.

### 2. HeadHunter Pipeline (`internal/hh`)
- **Search Ingestion**: Searches public vacancies per configured query and writes raw entries to `ads`.
- **Pre-LLM Deduplication**: Checks `hh_id` and normalized `(Title, Employer)`. If duplicate: attaches URL and skips LLM.
- **HTML Cleaning**: Strips tags and unescapes entities from vacancy descriptions (`CleanHTML`).
- **LLM Ranking & Persistence**: Evaluates relevance via `llm.RankJob` and upserts directly into `jobs`.

### 3. Digest Delivery (`internal/digest`)
- Gathers jobs scored since yesterday matching threshold (`score >= ai_min_score`, default 70%).
- Sorts strictly by score descending.
- Deterministically renders compact bullet summaries via Go `text/template`.
- Splits into message chunks (<=3900 runes) and delivers via Telegram Bot API.
