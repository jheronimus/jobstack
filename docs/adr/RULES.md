# Project Rules

Ground rules for the jobstack rewrite. These are non-negotiable defaults;
deviations require an explicit written rationale in a PR or ADR.

---

## 1. Minimal Own Code

Prefer orchestrating external libraries over reimplementing their logic.
If a well-maintained library already solves a problem, use it. Conversely,
do not pull in a dependency for a single rarely-used function — write
those dozen lines yourself instead.

## 2. Fixed Scope

jobstack targets **non-tech roles in tech/digital**: marketing, product
management, and content. This scope is hardcoded into the system, not
enforced through user prompts. Every feature — which Telegram channels to
monitor, which HH.ru filters to apply, how the LLM classifier is prompted —
derives from this scope. When in doubt, ask: "does this serve that target
audience?" If not, leave it out.

## 3. Self-Contained Modules

Each capability (fetch from Telegram, fetch from HH.ru, classify, build
digest, deliver) lives in its own module and can be run and tested
independently. No capability should depend on the internal state of another
at import time. Integration happens at the orchestration layer only.

## 4. Settings Separation

Global operator settings (LLM endpoint, API keys, source channels) are managed
through the admin WebUI. User-owned settings (digest schedule, filters, HH.ru
session) are managed through the Telegram bot. The two surfaces do not share
configuration screens or storage keys.

## 5. Multi-User by Design

jobstack is structurally multi-user from day one. Preferences, HH sessions,
schedules, digests, and per-user pipeline state are keyed by `user_id`; queries
and service entry points require that identity. Channels, global settings, and
the collected ad pool are explicitly global.

Telegram collection and normalization are explicitly global and not user-specific.
Normalization must apply only generic, user-agnostic filters (e.g. removing
non-jobs, promotional posts, spam) to produce a shared ad pool suitable for any user.

Mutable per-user clients, sessions, or current-user state must not be global.
The current deployment executes one user through `run_for_user(user_id)`.
Onboarding, authorization hardening, quotas, concurrent fan-out, and load tests
are deferred until more users are planned.

## 6. Deterministic Pipeline First

If a pipeline step can be done by plain code — deduplication, date
filtering, formatting, sorting by a numeric score — it must be. LLM calls
are reserved for steps that genuinely require judgement: relevance scoring,
brief summarisation. Scripted steps are cheaper, faster, and produce
consistent output.

## 7. No Overengineering

The simplest architecture that delivers the current feature is the right
architecture. Do not plan for scale, edge cases, or user scenarios that have
not materialised. Do not add abstractions, layers, or configurability before
they are needed. Prefer iterative delivery with clear, working deliverables
at each stage over upfront completeness.

When in doubt, ask: "does this complexity exist to solve a problem we have
today?" If not, leave it out.

## 8. Lean Dependencies

A dependency earns its place by replacing more code than it adds. Prefer
libraries that do one job well, carry few transitive deps, and impose no
opinion on the rest of the project. Reject batteries-included frameworks
that want to own the architecture — the event loop, the config system, the
data model. When two libraries solve the same problem equally well, pick the
one with fewer transitive dependencies.

## 9. No Code from Old Jobstack

The pre-restart implementation was removed entirely (the `jobstack-old` /
`jobstack-go` branches are deleted). Do not reintroduce patterns from it from
memory or old backups. Every module is written from scratch unless a specific
exception is agreed explicitly.
