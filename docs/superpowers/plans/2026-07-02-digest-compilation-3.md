# Digest Compilation Plan: Digest Output

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Repair invalid fields and render exactly one ranked Telegram HTML message.

**Architecture:** Deterministic validation protects source URLs; one normalization retry repairs other fields. Rendering greedily admits entries by section and score until 4096 characters.

**Tech Stack:** Python 3.12, aiogram, pytest.

---

### Task 1: Entry validation and repair

**Files:** Modify `src/jobstack/digest/validate.py`, `src/jobstack/telegram/filter.py`; test `tests/test_digest_create_validate.py`.

- [ ] Write failing tests for empty/placeholder/Markdown title or company, canonical Telegram and HH URLs, invalid schemes, bounded URL candidates, and one repair followed by omission.
- [ ] Run the target test file; expect missing validator failures.
- [ ] Implement `validate_ad(ad) -> list[str]`: title and employer are required; reject Markdown markers and placeholders; URL must be `http`/`https` with a host. Never request it.
- [ ] Implement `repair_ad(ad, raw_post, candidates, ...)`: call the normalization stage for one item, preserve the canonical URL, allow another URL only when it equals a deterministically extracted candidate, record `action="repair"`, and return `None` after failed revalidation.
- [ ] Run tests; expect PASS. Commit `feat: repair malformed digest entries`.

### Task 2: One-message renderer

**Files:** Modify `src/jobstack/digest/create.py`, `src/jobstack/digest/validate.py`; test `tests/test_digest_create_validate.py`.

- [ ] Write failing tests for the agreed entry shape, omission of optional punctuation, score order, three headings, supported HTML only, no `Без названия`, no original excerpts, and length ≤4096 with lowest-ranked overflow omitted.
- [ ] Run tests; expect failures from fallback/multi-message behavior.
- [ ] Replace `assemble_digest_messages` with:

```python
def assemble_digest(
    ads: list[dict[str, Any]], classifications: list[dict[str, Any]]
) -> tuple[str, list[str]]:
    """Return one message and fingerprints omitted by the size limit."""
```

Format `<b>title</b> in <i>company</i>, mode, salary`, then a blank line, escaped reasons, and `<a href="...">Открыть вакансию</a>`. Build all three headings first; admit strong, moderate, then weak entries sorted by `score` descending while the complete candidate stays ≤4096.
- [ ] Delete fallback rendering and continuation logic. Make `validate_digest(message: str)` reject unsupported tags, unbalanced HTML, and oversized output.
- [ ] Run tests; expect PASS. Commit `feat: render one ranked Telegram digest`.

### Task 3: Delivery

**Files:** Modify `src/jobstack/bot/delivery.py`; test `tests/test_bot_and_users.py`.

- [ ] Write a failing test asserting exactly one `send_message`, no fallback after validation error, HTML parse mode, and returned digest text for persistence/preview.
- [ ] Implement `send_digest(...) -> str`: assemble, validate, send once, and propagate failures.
- [ ] Run the target tests; expect PASS. Commit `feat: deliver digest as one message`.
