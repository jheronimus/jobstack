# Me and Personal Boundary Design

## Goal

Separate shared server administration from work performed for the database-selected
`me` user. Changing `me` must switch every personal setting, HH session, manual
job, and displayed status without code or deployment changes.

## Scope

The dashboard retains shared AI and Telegram status plus Telegram collection.
A new **Me** section contains HH authentication and the four user-centric jobs:
digest pipeline, HH collection, HH resume raise, and HH activity refresh.

Navigation gains a **Personal** tab after **Users** only while an approved `me`
user exists. Personal displays the selected user's identity and edits:

- personal role and domain criteria appended to the shared classifier prompt;
- HH search queries, one non-empty query per line.

The initial values come from the legacy deployment on `agent@server`: personal
criteria are extracted from its classification prompt without its shared JSON
protocol, and its current 11 HH search queries are imported. This is a one-time
database seed for the current `me`, not a runtime dependency on that host.

## Persistence and identity

`user_prefs` remains the owner of user targeting. It gains a non-null JSON field
for HH search queries, defaulting to an empty list. Existing `custom_prompt`
continues to store only personal criteria. Reads and writes join through the sole
approved `users.is_me = 1` row.

A partial unique index permits at most one `is_me = 1` row. Selecting a new `me`
still clears the old designation and sets the approved target in one transaction.
The Personal tab disappears when there is no approved `me`.

Schedules remain in `global_settings`: they define when the single deployment
runs its selected user's jobs. Personal job data never lives there.

## Job execution and status

Starting a personal run first resolves the current `me`, then writes that
`telegram_id` into its run row. Background work reads the run's stored user ID
instead of resolving `me` again. A later `me` change therefore affects new runs
but cannot redirect an in-flight run.

The three HH run tables gain `user_id`, matching `pipeline_runs`. Dashboard status
queries filter personal run history by the current `me`; Telegram collection
remains global. A personal manual trigger returns a clear conflict response when
no approved `me` exists. HH collection and activity receive the stored user's
queries; HH session cookies come only from that user's `hh_sessions` row.

HH authentication status becomes a separate endpoint used by the Me section. It
loads the selected user's cookies from SQLite and passes them directly to the HH
checker. The shared status endpoint checks only AI and Telegram and no longer
reads `preseed/hh_cookies.json`.

## UI behavior

The dashboard keeps its existing page and styling. Shared and Me job tables reuse
one schedule-table partial or equivalent Jinja macro to avoid divergent controls.
When no `me` exists, the Me section shows a concise instruction to select an
approved user and renders no personal controls.

Personal uses a normal server-rendered form. Saving performs an upsert for the
currently selected `me`; whitespace-only query lines are removed and ordering is
preserved. If `me` changes between rendering and submission, the submitted user
ID must still match the current `me`, otherwise the request fails without writing.

## HH resume raise finding

Live read-only inspection found two resume cards. Two runs on 2026-07-02 each
raised one different resume; their next eligible times were independently shown
as 09:53 and 11:57. The count of one per run was caused by separate HH cooldowns,
not by only discovering one resume.

The raise implementation will report discovered, actionable, and raised counts
where available, and tests will cover multiple simultaneously actionable controls.
It will not attempt to bypass HH cooldowns or claim that unavailable resumes were
raised.

## Errors and tests

Database helpers fail explicitly for missing, multiple, or unapproved `me` rows,
missing HH cookies, malformed stored query JSON, and stale Personal submissions.
Templates do not expose cookie contents.

Tests cover migration defaults and uniqueness; conditional navigation; Personal
read, save, and user switching; database-backed HH auth; per-user status history;
run identity capture; query propagation; missing-`me` responses; and multi-resume
raise behavior. The final gate is `just verify`.
