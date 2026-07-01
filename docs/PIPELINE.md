# Pipeline

Three stages run in sequence. Global Telegram collection runs once per
schedule. HH.ru collection and Stages 2–3 run through `run_for_user(user_id)`.

---

## Stage 1 — Collection and normalization

**Input:** raw Telegram messages + HH.ru browser results since last checkpoint
**Output:** `ads` table populated with structured, deduplicated job ads

1. **Fetch Telegram globally** — Telethon collects each channel once.
2. **Fetch HH.ru per user** — Playwright searches with that user's browser
   session and search settings.
3. **Dedup** — Telegram message IDs and HH vacancy IDs are checked against the
   shared `ads` table. Already-seen items are dropped.
4. **Normalize** — Heuristic metadata extraction (work mode, salary, contacts).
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

1. **Build** — Assemble entries according to `DIGEST.md` (e.g., group by fit level).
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

A `croniter` asyncio loop fires the pipeline on the configured cron schedule
(stored in `global_settings`).

**Missed-run recovery:** on startup, if `pipeline_runs.last_run_at` shows the
last due time was missed (process was down), Stage 1 runs immediately before
the normal schedule resumes.

The scheduler currently calls `run_for_user(user_id)` for one enabled user.
Later it can enumerate due users without changing the per-user pipeline.

**Manual trigger:** WebUI sends an `asyncio.Event`; the scheduler runs the
pipeline outside its normal schedule.
