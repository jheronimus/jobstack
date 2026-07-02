# Hourly Telegram Collection Design

## Goal

Run the existing global Telegram fetch-and-normalize job hourly, independently
of the daily user-specific digest. Do not generalize scheduling to HH.ru or
other jobs yet.

## Job behavior

One collection run keeps the existing sequence:

1. fetch every Telegram message newer than each channel checkpoint;
2. persist raw text posts with database deduplication;
3. normalize them through the current retry-and-subdivision mechanism;
4. persist normalized ads;
5. advance channel checkpoints after normalization;
6. prune retained data and record the run result.

The existing `ai_attempts` rows remain the diagnostic record for provider,
parsing, retry, subdivision, and final singleton-omission failures. No pending
normalization state or separate normalization worker is added. If a run crashes
before checkpoints advance, the next run may fetch the same Telegram messages;
raw inserts and normalized ads remain idempotent.

## Scheduler

FastAPI lifespan starts one Telegram-only scheduler task. It reads the persisted
collection schedule, calculates the next future occurrence, sleeps until that
time, creates a `collection_runs` row, and starts the existing collection
runner. After every tick it calculates a new future occurrence. It never replays
missed occurrences after downtime.

Production collection runs at five minutes past every UTC hour. Fresh databases
default to `collection_run_at = '00:05'` and
`collection_repeat_hours = 1`. Deployment explicitly updates those two values
in the existing production database. Digest and HH.ru settings remain unchanged.

The current schedule endpoint continues to control the Telegram schedule. The
scheduler waits on both its next deadline and a process-local schedule-change
event. Updating the collection schedule sets that event, causing immediate
recalculation; updates for other job kinds do not wake this scheduler. No
generic scheduler is introduced for the other stored job settings.

## Overlap and lifecycle

Scheduled and manual Telegram collection share one process-local
`asyncio.Lock`. A runner that finds the lock held does not wait. It marks its
newly created run row `skipped`, sets `completed_at`, records
`Collection already running`, and returns. No delayed task or retry queue is
created; a later checkpointed run catches up.

The scheduler task is cancelled and awaited during application shutdown. A
process restart clears the lock because any old worker has also stopped. Old
`running` rows do not act as locks.

## Digest cutoff

Digest behavior does not change. The pipeline loads only ads whose `added_at`
is no later than that pipeline run's `started_at`. Normalization completing
after the cutoff naturally rolls into the following digest.

## Verification

Tests use controlled clocks and short waits to prove future-time calculation,
hourly scheduling, run-row creation, event-driven reload, clean cancellation, and
overlap skipping for both manual and scheduled invocations. Existing collection,
retry, checkpoint, digest-cutoff, and retention tests remain green.

After `just verify`, deploy to `server.local`, update only the Telegram schedule,
restart the service, and verify the scheduler task is active. Observe one
scheduled run row and confirm that an overlapping manual trigger is marked
`skipped` without affecting the active run.
