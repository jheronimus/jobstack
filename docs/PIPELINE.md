# Pipeline

Three stages run in sequence. Stage 1 runs once per day, shared across all
users. Stages 2 and 3 run once per user per day.

---

## Stage 1 — Pre-filter (global)

**Input:** raw Telegram messages + HH.ru API results since last checkpoint
**Output:** `ads` table populated with structured, deduplicated job ads

1. **Fetch** — Telethon collects new messages per channel; HH.ru API queried
   with configured filters. Both yield raw text.
2. **Dedup** — Message IDs checked against `ads` table. Already-seen items
   dropped without LLM.
3. **LLM pre-filter** — System prompt only. Removes: non-job posts, events,
   promo content, people-seeking-work posts, same ad appearing across
   multiple channels. Output: valid JSON array of job ads.
4. **Persist** — Cleaned ads written to `ads` with `domain` inherited from
   the source channel's Telegram folder.

_LLM call: one batch per run. System prompt only. No user context._

---

## Stage 2 — Shortlisting (per user)

**Input:** today's `ads` pool + `user_prefs` for this user
**Output:** ranked shortlist of relevant ads

1. **Load** — Read all ads from today's pool.
2. **LLM score** — System prompt + user preference prompt concatenated. LLM
   returns a relevance score (0–10) and brief reason for each ad.
3. **Filter** — Ads below threshold dropped. Remainder ranked by score.

_LLM call: one per user. System prompt + user prompt._

**User prompt** is free text set via bot menu:

```
I am looking for [role] in [domain].
Work mode: [remote / hybrid / on-site].
[Optional additional criteria.]
```

Later versions replace free text with structured fields assembled into this
format automatically.

---

## Stage 3 — Digest validation and delivery (per user)

**Input:** ranked shortlist for this user
**Output:** Telegram message delivered to user

1. **Build** — Shortlist assembled into formatted digest text.
2. **Deterministic lint** — Validates: URLs are reachable, digest fits
   Telegram's 4096-char limit, markdown formatting is intact.
3. **LLM validation** — System prompt only. Checks coherence: no truncated
   entries, no obviously wrong data, text reads sensibly.
4. **Deliver** — aiogram sends validated digest to user.
5. **Record** — Written to `digests` with timestamp.

_LLM call: one per user. System prompt only. No user context._

---

## System prompts

Three system prompts, one per stage. Stored in `global_settings`, editable
via WebUI.

| Stage | Prompt purpose |
|---|---|
| 1 | Scope rules, noise-removal criteria, output JSON schema |
| 2 | Relevance scoring rubric, domain definitions |
| 3 | Digest format spec, coherence requirements |

---

## Scheduler

A `croniter` asyncio loop fires the pipeline on the configured cron schedule
(stored in `global_settings`).

**Missed-run recovery:** on startup, if `pipeline_runs.last_run_at` shows the
last due time was missed (process was down), Stage 1 runs immediately before
the normal schedule resumes.

**Manual trigger:** WebUI sends an `asyncio.Event`; the scheduler loop picks
it up and runs the pipeline out of schedule.
