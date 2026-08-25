# Pipeline

## Problem

Layered and fragmented pipeline abstractions waste LLM tokens, make error recovery difficult,
and introduce points of failure where job postings can be silently dropped.

## Solution

Jobstack executes a clean, sequential 4-stage pipeline orchestrated by a background scheduler:

```
[ Telegram / HH ]
       │ (1. Fetch)
       ▼
   ┌───────┐
   │  ads  │ (Raw Payloads & Fingerprints)
   └───┬───┘
       │ (2. Deterministic Filter + Normalization Prompt)
       ▼
   ┌───────┐
   │ jobs  │ (Structured Vacancies)
   └───┬───┘
       │ (3. Classification Prompt)
       ▼
 [ Scored Matches ]
       │ (4. Go Template Rendering)
       ▼
   ┌─────────┐
   │ digests │ (Delivered via Telegram Bot)
   └─────────┘
```

### Stage 1: Ingestion
- Ingests raw posts from Telegram channels and HeadHunter search queries.
- Computes SHA-256 fingerprint of cleaned raw text.
- Inserts new rows into `ads` table with `ON CONFLICT(id) DO NOTHING` and `fingerprint` index check to drop duplicate reposts.

### Stage 2: Normalization
- Applies cheap deterministic pre-filters (prunes spam, crypto, webinars, promo).
- Executes the *Normalization Prompt* on pending raw ads to extract structured fields (title, employer, location, work mode, salary, clean body).
- Persists structured records into the `jobs` table (`ads_id` 1:1 foreign key).
- Marks raw record in `ads` as processed.

### Stage 3: Classification
- Loads unprocessed entries from `jobs`.
- Executes the *Classification Prompt* with single-user criteria, target roles, and rubric.
- Assigns relevance score and fit tier (`Рекомендую`, `Можно рассмотреть`, `На всякий случай`) with fit rationale.

### Stage 4: Digest Assembly & Delivery
- Renders matching vacancies into the daily summary using the Go text template.
- Deterministically enforces Telegram character boundaries (max 4096 chars) and parse mode escaping.
- Delivers the digest via Telegram Bot API to the configured Telegram chat.
- Records the delivered message in the `digests` table.

## Examples

- Hourly fetch task ingests new raw posts without triggering classification.
- Daily digest task runs normalization and classification on pending ads, then delivers the formatted digest.

## See Also

- `internal/pipeline`
- `internal/fetch` / `internal/ingest`
- `internal/filter` (Normalization stage)
- `internal/rank` (Classification stage)
- `internal/digest`
- `internal/cron`
