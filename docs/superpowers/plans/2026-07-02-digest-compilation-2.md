# Digest Compilation Plan: AI Stages

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Normalize Telegram posts and classify current ads using the shared batch runner.

**Architecture:** Normalization preserves source ground truth and creates stable per-vacancy fingerprints. Classification accepts ads explicitly instead of loading the whole database.

**Tech Stack:** Python 3.12, SQLite, asyncio, pytest.

---

### Task 1: Russian normalization and stable identity

**Files:** Modify `preseed/prompts/filter.txt`, `src/jobstack/telegram/filter.py`, `src/jobstack/telegram/store.py`; test `tests/test_telegram_filter.py`, `tests/test_telegram_store.py`.

- [ ] Write failing tests: the request uses Russian labels; a post titled like an article yields the actual job-position title; two vacancies split from one post get distinct stable fingerprints; original body and canonical URL survive.
- [ ] Run those test files; expect failures for English payload and duplicate identity.
- [ ] Rewrite the prompt in Russian with untrusted-input boundaries and strict JSON fields: `source_fingerprint`, `title`, `company`, `description`, `location`, `work_mode`, `salary`, `url`. State that `title` is the position, never the article/post headline, and values must not be guessed.
- [ ] Reconcile model output against input fingerprints. Attach `body` from the raw post and compute:

```python
def normalized_fingerprint(source_fp: str, title: str, index: int) -> str:
    value = f"{source_fp}\0{title.strip().casefold()}\0{index}"
    return hashlib.sha256(value.encode()).hexdigest()
```

- [ ] Route requests through `run_json_batches` with stage `normalize`, the full prompt budget, and current `run_id`; reject malformed items instead of returning an empty global result.
- [ ] Run tests; expect PASS. Commit `feat: normalize Telegram vacancies through AI`.

### Task 2: Context-aware classification

**Files:** Modify `preseed/prompts/classification.txt`, `src/jobstack/digest/classify.py`, `src/jobstack/agent/prompt.py`; test `tests/test_digest_classify.py`.

- [ ] Write failing tests proving `filter_and_classify_ads(ads, ...)` never queries historical rows, includes the Russian custom prompt in budgeting, sorts by score later without filling omitted fingerprints as rejects, and preserves successful halves after a failed batch.
- [ ] Run `uv run pytest tests/test_digest_classify.py -v`; expect signature/behavior failures.
- [ ] Rewrite the classification prompt in Russian. Define the three tracks, score bands, `fit`, risks, short factual Russian reasons, rejection rules, exact fingerprint echo, and strict JSON-only output.
- [ ] Change the public API to accept `ads: list[dict[str, Any]]`, `run_id`, `attempt_conn`, and `ContextBudget`; apply deterministic rejection before `run_json_batches` stage `classify`.
- [ ] Add optional `max_tokens` to `execute_prompt` and include it in the API payload so output reservation is enforceable.
- [ ] Validate `fit`, integer score 0–100, nonempty reasons for accepted ads, and exact fingerprints. Omitted/malformed items trigger retry rather than synthetic rejection.
- [ ] Run tests; expect PASS. Commit `feat: classify current ads with adaptive batches`.
