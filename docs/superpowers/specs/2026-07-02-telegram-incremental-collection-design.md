# Incremental Telegram Collection Design

## Goal

Replace temporary channel and message limits with complete incremental
collection from every explicit channel in the `HR` Telegram folder. Collection
must not depend on Telegram unread state, must recover after downtime, and must
keep database growth bounded.

## Checkpoints

Add `telegram_channel_checkpoints` with one row per channel:

- `channel_id` primary key;
- `last_message_id`, the highest history item observed successfully;
- `updated_at`, the successful checkpoint time.

The collector loads checkpoints before connecting. For a checkpointed channel,
it requests every message with an ID greater than `last_message_id`, without a
count limit. For an unseen channel, it walks history only to a single UTC cutoff
captured at run start: 24 hours earlier. This bootstrap applies independently
when a channel is first added later.

The observed high-water mark includes non-text history items so media-only posts
are not scanned repeatedly. Only non-empty text messages enter raw storage and
AI normalization. Telegram unread state is neither read nor modified.

## Success and retry behavior

The fetch result carries text posts and proposed per-channel high-water marks.
A channel that cannot be read contributes neither posts nor a new checkpoint.
The run may process other channels, but failed channels retain their old
checkpoints for retry. Successfully processed channels may advance, but any
channel failure marks the overall run failed and identifies the affected
channels in its error summary.

Raw posts are persisted before normalization. Checkpoints advance only after
normalization and normalized-ad persistence complete successfully. A crash
before checkpoint advancement causes safe re-fetching; existing raw and ad
uniqueness constraints make the retry idempotent.

The run summary reports channels discovered, succeeded, and failed as well as
text posts fetched and normalized. Temporary `TELEGRAM_TEST_CHANNEL_LIMIT`,
`limit_channels`, and production `limit_per_channel` use are removed.

## Retention

After each successful collection, prune:

- raw Telegram posts older than 7 days by source publication time;
- normalized ads from any source older than 90 days by `added_at`;
- AI attempt details older than 30 days.

Run summaries and digests remain indefinitely. Channel checkpoints remain
indefinitely and prevent retained-data cleanup from causing old history to be
fetched again. Cleanup executes transactionally and a cleanup failure fails the
collection run rather than silently skipping retention.

## One-time production reset

Before rollout on `server.local`, create a consistent SQLite backup. Then, in one
transaction, delete all rows from `raw_telegram_posts` and Telegram-sourced rows
from `ads`. Preserve HH.ru data, users, settings, digests, AI attempts, and run
history. This reset is an explicit deployment operation, not a schema migration.

The first post-deployment run bootstraps every `HR` channel from the preceding
24 hours and establishes checkpoints.

## Verification

Tests cover checkpointed and first-seen channels, unlimited incremental history,
media-only high-water marks, per-channel failures, retry idempotency, checkpoint
advancement ordering, and each retention boundary. The full `just verify` gate
must pass.

Production verification confirms the backup and reset, triggers one manual
collection, checks a checkpoint for every readable explicit `HR` channel, checks
that no bootstrap post predates the run cutoff, and confirms the next run fetches
only messages newer than those checkpoints.
