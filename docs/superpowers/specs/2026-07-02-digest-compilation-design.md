# Digest Compilation Design

## Goal

Produce one useful Telegram digest from the current collection run. Normalize
vacancies, classify them into the three sections in `docs/DIGEST.md`, and never
replace a failed AI run with a verbatim dump of every ad.

The live verification run is limited to 20 Telegram channels.

## Observed failures

- Collection stores raw Telegram posts directly in `ads`; all 89 deployed
  records therefore have no job title.
- The normalization/filter prompt exists but is not used by the live pipeline.
- One classification batch exception converts every ad to fallback output.
- Fixed five-item batches ignore the complete model context budget and multiply
  the chance of a request failure.
- Fallback excerpts preserve source Markdown while delivery uses Telegram HTML.
- Compilation loads the full historical `ads` table instead of the current run.

## Pipeline

The run uses these stages:

1. Collect posts from at most 20 channels during verification.
2. Normalize and filter raw posts with the Russian normalization system prompt.
   It extracts the job-position title, company, work mode, salary, and source
   URL; it must not treat an article or post headline as the job title.
3. Validate normalized records and persist only actual vacancies.
4. Classify only records from the current run with the Russian classification
   system prompt.
5. Sort accepted records by section and descending score.
6. Validate and repair malformed records individually.
7. Render the highest-ranked entries that fit one Telegram message and deliver
   it once.

Rejected, unclassified, and irreparable records are omitted. Their counts and
reasons remain observable to the operator.

## Context-aware requests

MiniMax M3 advertises 1,000,000 tokens and guarantees 512,000 through its API.
Jobstack uses 512,000 as its configurable ceiling with a 15% safety margin.

Every request must satisfy:

```text
estimated input + reserved output <= context limit * 0.85
```

Input estimation includes the system prompt, custom user prompt, request
wrapper, and serialized records. Output reservation scales with the requested
record count. The planner makes the largest ordered batch that fits. A gateway
deployment may override the model limit.

On a transient request or malformed-response failure, retry the same batch once.
If it still fails, subdivide it and retry each half. A terminal batch failure
affects only those records, not successful batches.

## Validation and repair

Title and company are required for a normal digest entry. Work mode and salary
are optional and are omitted without empty punctuation. Generated fields are
checked for empty values, placeholders, source Markdown, incoherent text, and
structural violations.

A malformed entry is sent once through the normalization prompt with its
original source record, then revalidated. If it remains invalid, omit it.

URLs are never invented by the model and are not fetched for reachability.
Telegram and HH canonical source URLs are authoritative. Additional candidates
may be extracted deterministically from source text; the model may select only
from that bounded candidate list. Invalid URLs cause omission if no canonical
source URL is available.

## Digest rendering

The three headings remain in this order: `Рекомендую`, `Можно рассмотреть`, and
`На всякий случай`. Each section keeps descending classifier score.

Entries follow `docs/DIGEST.md`:

```text
<job title> in <company>, <work mode>, <salary when present>

<reasons for inclusion>
<link>
```

The renderer emits supported Telegram HTML only and escapes source values. It
adds entries from highest to lowest score while the complete message remains at
or below 4096 characters. Lowest-ranked overflow entries are omitted. Delivery
sends exactly one message.

## Retry records and diagnostics

Every AI attempt is stored as a structured event and summarized in the system
journal. Events include run, stage, batch, attempt, fingerprints, item count,
token estimates, duration, retry reason, next action, outcome, error category,
sanitized error or response excerpt, and repaired fields. Actions distinguish
repeat, subdivision, repair, and omission. API keys and full prompts are never
logged.

Run summaries record counts for fetched, normalized, rejected, classified,
repaired, omitted, sectioned, and message-limit-truncated records. AI
unavailability, or no classification results for nonempty normalized input,
fails the run instead of sending a fallback digest.

## Verification

Regression tests cover full-request token budgeting, output reservation,
largest-fit batching, retry subdivision, per-entry repair, URL preservation,
current-run scoping, score ordering, supported HTML, and the single-message
limit. `just verify` must pass before deployment.

The deployed verification uses 20 channels, compiles a preview, checks its
diagnostics, then sends one validated message on `server.local`.
