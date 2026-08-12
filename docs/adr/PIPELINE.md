# Pipeline

Three stages run in sequence. Global Telegram collection runs hourly on its own scheduler, producing a shared, user-agnostic pool of normalized ads. HH.ru collection, classification, and digest delivery run per-user.

---

## Stage 1 — Collection and normalization

**Input:** raw Telegram messages (global, hourly) + HH.ru browser results (per user) since last checkpoint
**Output:** `ads` table populated with structured, deduplicated job ads

1. **Fetch Telegram globally (hourly)** — Telethon collects configured channels.
2. **Fetch HH.ru per user** — headless HTTP (curl_cffi) fetches search results
   and vacancy pages using the global search settings.
3. **Dedup** — Telegram message IDs and HH vacancy IDs are checked against the
   shared `ads` table. Already-seen items are dropped.
4. **Normalize** — For Telegram, the AI filter applies generic, user-agnostic rules to prune non-tech-role ads, promotions, spam, and non-jobs, then extracts heuristics (work mode, salary, contacts) to create a clean shared pool.
5. **Persist** — Ads written to `ads` table; domain comes from the Telegram
   source folder or the HH.ru search settings.

The WebUI manages global source channels and their domains. On startup or a
WebUI signal, Telethon synchronises the daemon account's subscriptions and
matching Telegram folders. The source folder supplies an ad's canonical domain.

---

## Stage 2 — Classification (per user)

**Input:** today's `ads` pool + `user_prefs` for this user
**Output:** in-memory classification results

1. **Load** — Read all ads from today's pool.
2. **Deterministic filter** — Apply safe, sparse regex checks (roundups, webinars)
   to filter out garbage ads locally without using LLM tokens.
3. **AI Classify** — Package the clean ads list into a single model prompt (within
   token limits) to query the AI completions model (via `agent/prompt.py`)
   in a single non-batched request.
4. **Parse** — Strip code fences, parse the JSON response, validate fingerprint
   alignment, and return structured fit and scoring metadata in memory.

---

## Stage 3 — Digest building and delivery (per user)

**Input:** in-memory classification results for this user
**Output:** Telegram message delivered to user

1. **Build** — Assemble entries according to `../DIGEST.md` (e.g., group by fit level).
2. **Deterministic lint** — Correct escaping, message boundaries, and length.
   Arbitrary vacancy URLs are not fetched for reachability checks.
3. **Repair** — Use the original vacancy to repair truncated, incoherent, or
   incomplete generated entries, then revalidate them.
4. **Fallback** — Failed repairs become original-text excerpts at the end of
   `На всякий случай`; formatting failure never silently drops a vacancy.
5. **Deliver and record** — Send via aiogram and store the result.

---

## System prompts

Prompts are stored in `global_settings` and editable through the operator WebUI.

| Stage | Prompt purpose |
|---|---|
| 2 | Relevance scoring rubric, domain definitions, output JSON schema |
| 3 | Entry validation and source-grounded repair |

---

## Scheduler

FastAPI lifespan starts a dedicated Telegram collection scheduler. It reads settings, calculates the next UTC occurrence, sleeps (waking early on schedule-update event), and triggers a run. It runs at 5 minutes past every UTC hour.

User-specific jobs (HH collection, raise, refresh, and digest pipeline) run on their own configured schedules.

**Overlap Guard:** Scheduled and manual Telegram collection share a process-local lock. If the lock is held, the incoming run is immediately skipped with a `skipped` status and logged.

