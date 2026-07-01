# Pipeline

Three stages run in sequence. Global Telegram collection runs once per
schedule. HH.ru collection and Stages 2–3 run through `run_for_user(user_id)`.

---

## Stage 1 — Collection and pre-filter

**Input:** raw Telegram messages + HH.ru browser results since last checkpoint
**Output:** `ads` table populated with structured, deduplicated job ads

1. **Fetch Telegram globally** — Telethon collects each channel once.
2. **Fetch HH.ru per user** — Playwright searches with that user's browser
   session and search settings.
3. **Dedup** — Telegram message IDs and HH vacancy IDs are checked against the
   shared `ads` table. Already-seen items are dropped without LLM.
4. **LLM pre-filter** — Delimited source data and a system prompt remove
   non-job posts, events,
   promo content, people-seeking-work posts, same ad appearing across
   multiple channels. Output: valid JSON array of job ads.
5. **Persist** — Cleaned ads written to `ads`; domain comes from the Telegram
   source folder or the HH.ru search settings.

_LLM calls: sequential batches of at most 20 items or 40,000 input characters._

The WebUI manages global source channels and their domains. On startup or a
WebUI signal, Telethon synchronises the daemon account's subscriptions and
matching Telegram folders. The source folder supplies an ad's canonical domain.

---

## Stage 2 — Shortlisting (per user)

**Input:** today's `ads` pool + `user_prefs` for this user
**Output:** ranked shortlist of relevant ads

1. **Load** — Read all ads from today's pool.
2. **LLM score** — The system rubric and generated user-preference prompt are
   separated from delimited ad data. The LLM returns a validated relevance
   score (0–10) and brief reason for each ad.
3. **Filter** — Ads below threshold dropped. Remainder ranked by score.

_LLM calls: sequential batches with the same item and character limits._

**User prompt** is free text set via bot menu:

```
I am looking for [role] in [domain].
Work mode: [remote / hybrid / on-site].
[Optional additional criteria.]
```

Editable prompts are personal-mode only. Before admitting other users,
structured settings generate an internal prompt users cannot view or edit.

---

## Stage 3 — Digest validation and delivery (per user)

**Input:** ranked shortlist for this user
**Output:** Telegram message delivered to user

1. **Build** — Assemble entries according to `DIGEST.md`.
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
| 1 | Scope rules, noise-removal criteria, output JSON schema |
| 2 | Relevance scoring rubric, domain definitions |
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
