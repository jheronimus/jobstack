# Normalization Improvement Roadmap

**Label:** `wayfinder:map`

## Destination

A written spec of decisions covering five improvements to the normalization step, ready to implement one by one: pre-LLM deterministic noise filter, cross-channel dedup (exact body + employer/title), a `responsibilities` field replacing the current free-form `description`, batch-size investigation for context-budget increase, and the associated `description → responsibilities` schema migration. When all tickets are closed, the classification step sees a leaner, cleaner, non-redundant input pool, and the hourly normalization run handles 50% more channels without proportional cost growth.

## Notes

Domain: normalization pipeline (`src/jobstack/telegram/filter.py`, `src/jobstack/storage/ads.py`, `src/jobstack/agent/prompts/filter.txt`, `PIPELINE.md`, `DIGEST.md`).

Skills to invoke per ticket: `/grilling`, `/domain-modeling`, `/plan`.

Standing preferences:
- Normalization must stay user-agnostic — no user preferences touch this stage.
- Changes must be safe trims: near-zero false-positive risk on real job ads.
- Schema changes require a migration in `storage/db.py`.

## Decisions so far

- [Audit current normalization noise floor](TICKET-1.md) — Rejection rate is 36.5%; prefix regexes are 100% safe (0.0% false positives) and catch 12.2% of noise; cross-channel (employer, title) duplicates affect 11.5% of ads.
- [Design pre-LLM deterministic noise filter](TICKET-2.md) — Designed 100% safe prefix regexes + <30 char length checks running at start of normalizer inside `telegram/filter.py` with structured logging.
- [Design `responsibilities` field contract](TICKET-4.md) — responsibilities field replaces description. Max length is 500 characters. Non-redundant format (short bullets or sentences). Optional, but drop ad if responsibilities and all other non-title fields are empty (strict gate).
- [Design cross-channel exact-body dedup](TICKET-3.md) — Pre-LLM exact dedup clones prior ads and skips LLM completely. Post-LLM dedup matches on case-folded alphanumeric title/company within 14 days and drops duplicates.
- [Plan `description → responsibilities` schema migration](TICKET-6.md) — Add nullable `responsibilities` column to `ads` table. Update normalizers, classification schema, and digest builder with dynamic fallback to `body[:500]` for existing/HH ads.

## Not yet specified

- Post-LLM `(employer, title)` dedup: the matching logic (exact vs. normalised string, case fold, how to handle null employer) depends on data patterns in the real DB. Needs a research pass on server.local before ticketing.
- Whether the pre-LLM deterministic filter warrants a configurable blocklist (editable via WebUI) or a hardcoded set — depends on how stable the signal-word list proves in practice.

## Out of scope

- Fuzzy/semantic dedup across channels (similarity embeddings, LSH) — out of scope; exact-match + employer/title covers the concrete case that prompted this effort. Re-evaluate if exact-match hit rate proves insufficient.
- Per-channel footer stripping using corpus analysis — out of scope; the `responsibilities` field redesign makes boilerplate in `body` irrelevant to classification.
- Model routing (cheap model for obvious noise) — out of scope; we're already on the cheapest available model.
- [Investigate and raise context-budget cap](TICKET-5.md) — Deferred to v2 by user request to focus on description fields first.

## Open tickets

| File | Title | Type | Status | Blocked by |
|---|---|---|---|---|
| [TICKET-1.md](TICKET-1.md) | Audit current normalization noise floor | `research` | closed | — |
| [TICKET-2.md](TICKET-2.md) | Design pre-LLM deterministic noise filter | `grilling` | closed | — |
| [TICKET-3.md](TICKET-3.md) | Design cross-channel exact-body dedup | `grilling` | closed | — |
| [TICKET-4.md](TICKET-4.md) | Design `responsibilities` field contract | `grilling` | closed | — |
| [TICKET-5.md](TICKET-5.md) | Investigate and raise context-budget cap | `research` | closed | — |
| [TICKET-6.md](TICKET-6.md) | Plan `description → responsibilities` schema migration | `grilling` | closed | — |
