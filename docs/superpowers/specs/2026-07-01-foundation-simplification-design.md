# Foundation Simplification Design

## Goal

Keep strong quality controls before implementation while removing checks and
architecture that create work without reducing realistic risk. Jobstack is
structurally multi-user but operationally single-user on `server.local` today.

## Deployment boundary

The operator-only admin WebUI remains on the trusted home network and is never
exposed directly to the public Internet. Documentation states this assumption.

Editable prompts are restricted to the personal deployment. Before admitting
other users, structured settings generate a hidden internal prompt.

## Ownership model

Build stable multi-user boundaries now:

- Preferences, HH sessions, schedules, digests, and per-user pipeline state are
  keyed by `user_id`; queries and service entry points require that identity.
- Channels, global settings, and the collected ad pool remain explicitly global.
- No mutable client, session, queue, or current-user state is shared globally.
- The scheduler currently invokes `run_for_user(user_id)` for one enabled user;
  later it can invoke the same boundary for every due user.

Schemas include ownership constraints and indexes now. Onboarding,
authorization hardening, quotas, fan-out, and load testing wait until additional
users are planned. This prevents a rewrite without speculative scale machinery.

## Collection and LLM limits

HH.ru collection uses Playwright browser automation, not the HH API. Browser
automation and cookie-backed actions are near-term product requirements.

Every LLM input is split at 20 items or 40,000 input characters, whichever is
reached first. Personal-mode batches run sequentially. Concurrency limiting is
introduced with multi-user execution rather than implemented now.

Telegram messages, vacancy text, and temporary custom prompts are untrusted
data. Prompts delimit this content, outputs use validated schemas, and source
identifiers and URLs are preserved deterministically.

## Digest behavior

The digest has three ordered sections:

1. `Рекомендую`
2. `Можно рассмотреть`
3. `На всякий случай`

Normal entries contain a linked title, company, available factual metadata,
and a short fit explanation. Score/category policy belongs to the classifier,
not the presentation specification.

Stage 3 performs the following sequence:

1. Build the digest from shortlisted structured vacancies.
2. Deterministically correct Telegram escaping, message splitting, and length.
3. Ask the LLM to repair truncated, incoherent, or structurally incomplete
   generated content using the original vacancy as ground truth.
4. Revalidate repaired content.
5. When repair fails, retain the vacancy as a safe original-text excerpt.

Fallback entries always appear at the end of `На всякий случай`, regardless of
their original relevance. A digest is not skipped when a safe fallback can be
delivered. Arbitrary vacancy URLs are never fetched merely to test reachability.

## Source and style rules

Application modules use the `src/jobstack/` package namespace. Empty
`__init__.py` files and direct submodule imports remain the default.

Function and module size use source lines of code (SLOC):

- Functions may contain at most 20 SLOC.
- Modules may contain at most 500 SLOC.
- Blank lines, comments, and docstrings do not count toward SLOC.

The requirement for pre-condition and post-condition comments around every loop
is removed. Comments explain non-obvious reasoning rather than restating code.

## Quality gate

The initial mandatory gate consists of:

- Ruff linting and format checking.
- Mypy type checking.
- Pytest with branch coverage and an 80% project coverage floor.

Compileall, Radon/CRAP, Vulture, Pylint duplicate detection, and Deptry are
removed. Duplicate-code enforcement returns when the codebase is large enough
to establish an evidence-based threshold. Deptry may return with the first
meaningful runtime dependency set.

The bootstrap test remains until the first real vertical slice replaces it. Its
purpose is limited to proving that test discovery, imports, and coverage
enforcement work.

## Repository workflow

Active development happens directly on `main`; the `testing` branch is retired
while `jobstack-old` remains an unchanged archive. CI runs the same verification
command as local development. GitHub Actions use full commit SHAs.

The pre-push hook continues to run the gate but does not lock configuration
files or instruct contributors to bypass all checks. Directly imported runtime
libraries, including Pydantic, are declared as direct project dependencies.

## Documentation changes

Existing documents will be reconciled with this design. `DIGEST.md` becomes the
canonical digest presentation specification. The README gains basic project and
development instructions, absolute local links are removed, and verification
documentation reports only checks actually executed.
