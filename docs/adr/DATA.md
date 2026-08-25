# Data Schema

## Problem

The legacy database contained 16+ tables handling multi-user state, abandoned features,
and duplicated columns across migrations.

## Solution

Jobstack maintains a minimal single-user SQLite database with **6 tables**:

### 1. `ads` (Raw Ingestion & Deduplication)
Stores immutable raw posts from Telegram and HeadHunter.

```sql
CREATE TABLE IF NOT EXISTS ads (
    id TEXT PRIMARY KEY,               -- e.g. "tg:1001:50" or "hh:123456"
    fingerprint TEXT NOT NULL,         -- SHA-256 hash of cleaned text (repost dedup)
    source TEXT NOT NULL,              -- 'telegram' or 'headhunter'
    category TEXT NOT NULL DEFAULT '', -- Telegram folder or HH search query
    payload TEXT NOT NULL,             -- Raw message text / JSON payload
    published_at TEXT NOT NULL,        -- Post origin timestamp (for retention pruning)
    processed_at TEXT                  -- NULL when pending, timestamp when normalized
);
CREATE INDEX IF NOT EXISTS idx_ads_fingerprint ON ads(fingerprint);
CREATE INDEX IF NOT EXISTS idx_ads_unprocessed ON ads(processed_at) WHERE processed_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_ads_published_at ON ads(published_at);
```

### 2. `jobs` (Normalized Vacancies)
Stores clean structured vacancy data extracted from raw postings.

```sql
CREATE TABLE IF NOT EXISTS jobs (
    ads_id TEXT PRIMARY KEY REFERENCES ads(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    employer TEXT NOT NULL,
    location TEXT,
    work_mode TEXT,
    salary TEXT,
    body TEXT NOT NULL,
    score INTEGER,
    tier TEXT,
    fit_reason TEXT,
    ranked_at TEXT
);
```
*(Origin URLs are computed deterministically from `ads_id`)*

### 3. `digests` (Delivered Digest History)
Stores historical Telegram digests for WebUI status preview.

```sql
CREATE TABLE IF NOT EXISTS digests (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at TEXT NOT NULL,
    digest_text TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'delivered'
);
CREATE INDEX IF NOT EXISTS idx_digests_created_at ON digests(created_at);
```

### 4. `settings` (User Configuration & Prompts)
Unified key-value configuration.

```sql
CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
```

### 5. `providers` (LLM Providers & Failover)
Stores configured LLM endpoints with priority ordering for automated failover.

```sql
CREATE TABLE IF NOT EXISTS providers (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    endpoint TEXT NOT NULL,
    model TEXT NOT NULL,
    api_key TEXT NOT NULL,
    priority INTEGER NOT NULL DEFAULT 1, -- Lower number = higher priority
    is_active INTEGER NOT NULL DEFAULT 1,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_providers_priority ON providers(priority ASC) WHERE is_active = 1;
```

### 6. `schedule` (Task Execution Schedule)
Defines execution frequency and timing for background tasks.

```sql
CREATE TABLE IF NOT EXISTS schedule (
    task_name TEXT PRIMARY KEY,          -- 'fetch', 'digest', 'cleanup'
    period TEXT NOT NULL,                -- 'daily' or 'every_n_hours'
    interval_hours INTEGER NOT NULL DEFAULT 1,
    first_run_time TEXT NOT NULL,        -- '09:00' (time of day)
    last_run_at TEXT,
    is_enabled INTEGER NOT NULL DEFAULT 1
);
```

## See Also

- `internal/store`
