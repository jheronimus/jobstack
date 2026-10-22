# Data Schema

## Problem

Legacy job scrapers suffer from duplicated data, fragile foreign keys, and loss of raw audit history when normalization rules evolve.

## Solution

Jobstack maintains a minimal single-user SQLite database with unified models defined in `internal/model` and stored across 7 dedicated tables:

### 1. `ads` (Raw Ingestion & Recovery Anchor)
Every item touched by Jobstack is persisted in `ads` before any LLM call or transformation:

```sql
CREATE TABLE IF NOT EXISTS ads (
    id TEXT PRIMARY KEY,               -- e.g. "tg:-100123:456" or "hh:123456"
    fingerprint TEXT NOT NULL,         -- SHA-256 hash of cleaned text
    source TEXT NOT NULL,              -- 'telegram' or 'headhunter'
    hh_id TEXT,                        -- Extracted HH vacancy ID
    tg_id TEXT,                        -- Extracted TG channel:message ID
    category TEXT NOT NULL DEFAULT '', -- Telegram folder name or HH search query
    payload TEXT NOT NULL,             -- Raw message text or API JSON payload
    published_at TEXT NOT NULL,        -- Original publication timestamp
    processed_at TEXT                  -- NULL when pending/failed, timestamp when completed
);
```

### 2. `jobs` (Normalized & Ranked Vacancies)
Holds fully cleaned, structured vacancies evaluated by LLM:

```sql
CREATE TABLE IF NOT EXISTS jobs (
    ads_id TEXT PRIMARY KEY REFERENCES ads(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    employer TEXT NOT NULL,
    location TEXT,
    work_mode TEXT,                    -- remote, hybrid, office
    salary TEXT,
    body TEXT NOT NULL,                -- Clean 3-5 bullet points of responsibilities
    score INTEGER,                     -- LLM relevance score (0-100)
    fit_reason TEXT,                   -- 1-2 sentence evaluation rationale in Russian
    ranked_at TEXT,
    extra_urls TEXT DEFAULT ''         -- Comma-separated links from duplicate reposts
);
```

### 3. `digests` (Delivered Digest History)
Stores formatted Telegram digest text and delivery status (`delivered`, `pending_delivery`, `failed`).

### 4. `schedule` (Scheduler Task Coordination)
Coordinates background intervals and health statuses for `tg`, `hh`, `digest`, `hh_raise`.

### 5. `settings` (Runtime Key-Value Store)
Stores user configuration: `ai_look_for`, `ai_avoid`, `ai_min_score`, `ai_system_prompt`, `telegram_token`, `telegram_chat_id`, `hh_cookies`, `hh_queries`.

### 6. `leaderboard` & `bugs`
Records human verdicts (like/dislike) from the `/swiper` card deck and normalization issue reports.
