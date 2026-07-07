# Design cross-channel exact-body dedup

**Type:** `wayfinder:grilling`
**Map:** [MAP.md](MAP.md)
**Status:** closed

## Question

How should cross-channel deduplication work across two stages:

**Stage A — exact body dedup (pre-LLM):**
- Normalisation strategy for body text before hashing (strip whitespace, lowercase, strip URLs?)
- Where in the pipeline does this check happen — at save_raw_posts, before normalization batching, or in the store step?
- What to do when a duplicate is detected: drop silently, keep the first occurrence, keep the one from the higher-authority channel?
- How to handle the cross-run case (same ad appears Monday in channel A, Tuesday in channel B — raw_telegram_posts already has the first; second run must detect it)?

**Stage B — (employer, title) dedup (post-LLM):**
- String normalisation: case fold, strip punctuation, how to handle null employer?
- Time window: deduplicate within last N days only, or globally?
- Which ad to keep when a duplicate is found?

## Answer

### Stage A — Exact Body Dedup (Pre-LLM)
1. **Normalisation Strategy:**
   - Lowercase the entire raw text.
   - Strip all whitespace characters (spaces, tabs, newlines).
   - Strip all URLs using a standard regex (e.g. `https?://[^\s\)]+`) to ensure posts differing only by tracking/affiliate links are matched.
   - Compute the SHA-256 hash of this normalised text.
2. **Pipeline Location:**
   - Inside `_run_collection` in `src/jobstack/server/runners.py`, immediately after saving the raw posts.
3. **Execution & Duplicate Resolution:**
   - For every fetched raw post, check if its normalised body hash already exists in `raw_telegram_posts` (from past runs) or in `ads` (as `source_fingerprint`).
   - If a duplicate is detected:
     * Do **NOT** send the raw post to the LLM normalizer.
     * Query the `ads` table for all previously normalized ads belonging to the first post's fingerprint.
     * Clone those ads, updating their `url`, `channel`, and `published_at` to match the new post, and save them.
     * If the first post resulted in 0 ads (was rejected), record the new post as successfully processed/rejected without calling the LLM.

### Stage B — (Employer, Title) Dedup (Post-LLM)
1. **Normalisation Strategy:**
   - Lowercase and strip all non-alphanumeric characters from `employer` and `title`.
   - If `employer` is null/empty, skip post-LLM dedup for that item (cannot safely dedup without company name).
2. **Time Window:**
   - Only look for duplicates within the last **14 days** (based on `added_at`).
3. **Duplicate Resolution:**
   - Keep the oldest ad (first by `published_at` / `added_at`).
   - Update the oldest ad's `url` to include both links (or keep both but classification only runs on the first).
   - Mark newer duplicate ads as closed/ignored, saving downstream classification tokens.

