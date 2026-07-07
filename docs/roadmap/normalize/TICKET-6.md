# Plan `description → responsibilities` schema migration

**Type:** `wayfinder:grilling`
**Map:** [MAP.md](MAP.md)
**Status:** closed

## Question

What is the migration plan for renaming `description` to `responsibilities` across the codebase?

Consumers to update (to verify and spec in order):
- `storage/db.py` — ALTER TABLE migration + column rename
- `storage/ads.py` — `build_ad_row`, `load_pending_ads`, field mapping
- `telegram/filter.py` — `_ground_item` key name
- `agent/prompts/filter.txt` — output schema field name
- `agent/prompts/classification.txt` — reads which field?
- `digest/` — does the digest builder read description/responsibilities?
- `server/` — does the WebUI expose description anywhere?
- `hh/` — HH normaliser produces `description`?
- `PIPELINE.md`, `DIGEST.md`, `ARCHITECTURE.md` — doc updates

## Answer

### 1. Database Schema Migration (`src/jobstack/storage/db.py`)
- **Add Column:** In `run_migrations(conn)`, check if `responsibilities` exists in the `ads` table. If not, run:
  `ALTER TABLE ads ADD COLUMN responsibilities TEXT;`
- **Initial Schema Update:** In `_MIGRATIONS[2]` (the `CREATE TABLE ads` statement), add `responsibilities TEXT` so new databases are created with this column.
- **No Backfill:** Existing rows will have `responsibilities` as `NULL`. The codebase will dynamically fall back to `body[:500]` for these rows.

### 2. Database Layer (`src/jobstack/storage/ads.py`)
- **`upsert_ads`:** Add `responsibilities` to the INSERT and ON CONFLICT DO UPDATE queries:
  * Insert: `... work_mode, salary, contacts, url, responsibilities) VALUES (..., :responsibilities)`
  * Update: `responsibilities = excluded.responsibilities`
- **`build_ad_row`:** Extract `"responsibilities": post.get("responsibilities")` from the incoming dictionary. Do not use fallbacks here; HH and raw Telegram posts will pass `None`.

### 3. Telegram Collector (`src/jobstack/telegram/filter.py`)
- **System Prompt (`filter.txt`):** Replace `"description": "краткое фактическое описание"` with `"responsibilities": "обязанности и требования"` and instruct the model to produce a bullet list up to 500 characters, excluding title/company/salary/format.
- **JSON Parsing (`_parse_normalization_response`):** Map `"responsibilities": item.get("responsibilities")` inside `_ground_item`.

### 4. Headhunter Collector (`src/jobstack/headhunter/store.py`)
- **HH Normalizer (`_normalize_job`):** Map `"responsibilities": None`. The HH parsing will keep it null.

### 5. Classification step (`src/jobstack/digest/classify.py` and prompts)
- **Classification system prompt (`classification.txt`):** Update schema to receive `"responsibilities"` instead of `"description"`. Instruction to score against this field.
- **Prompt input serialization (`_normalize_job_for_prompt`):**
  ```python
  # Fallback: if responsibilities is null (HH or pre-migration ads), fall back to body[:500]
  resp = job.get("responsibilities") or (job.get("body") or "")[:500]
  return {
      ...
      "responsibilities": resp.strip(),
      ...
  }
  ```

### 6. Digest Builder (`src/jobstack/digest/create.py`)
- **`_format_entry`:** Update formatting to include the extracted responsibilities:
  ```python
  responsibilities = ad.get("responsibilities") or (ad.get("body") or "")[:500]
  resp_text = f"\n\n{html.escape(responsibilities)}" if responsibilities else ""
  # Include resp_text in returned string
  ```

### 7. Documentation Updates
- Update `PIPELINE.md` and `DIGEST.md` to document the new `responsibilities` database column and fallback behaviors. Keep changes brief to stay under the 5 KB limit.

