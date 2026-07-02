# Digest Compilation Plan: AI Foundation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add prompt-inclusive request budgeting, adaptive retries, and persistent attempt records.

**Architecture:** A reusable batch runner owns retry/subdivision. Callers supply serialization, parsing, and a SQLite-backed event sink.

**Tech Stack:** Python 3.12, SQLite, asyncio, pytest.

---

### Task 1: Persistent attempt records

**Files:** Modify `src/jobstack/storage/db.py`; create `src/jobstack/agent/attempts.py`; test `tests/test_storage_db.py`.

- [ ] Write a failing migration test asserting `ai_attempts` has `run_id`, `stage`, `batch_id`, `attempt`, `fingerprints_json`, `item_count`, `input_tokens`, `reserved_output_tokens`, `duration_ms`, `reason`, `action`, `outcome`, `error_type`, `error_message`, `response_excerpt`, `repaired_fields_json`, and `created_at`.
- [ ] Run `uv run pytest tests/test_storage_db.py::test_run_migrations -v`; expect missing-table failure.
- [ ] Add the `CREATE TABLE IF NOT EXISTS ai_attempts` migration and this API:

```python
def record_attempt(conn: sqlite3.Connection, event: AttemptEvent) -> None:
    conn.execute(
        "INSERT INTO ai_attempts (run_id, stage, batch_id, attempt, "
        "fingerprints_json, item_count, input_tokens, reserved_output_tokens, "
        "duration_ms, reason, action, outcome, error_type, error_message, "
        "response_excerpt, repaired_fields_json, created_at) "
        "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
        event.as_row(),
    )
    conn.commit()
```

`AttemptEvent` is a frozen dataclass with those fields; `as_row()` JSON-encodes lists and truncates sanitized messages/excerpts to 2000 characters.
- [ ] Test insertion, truncation, and that secrets named `api_key` or `Authorization` are replaced with `[redacted]`; run the two test files and expect PASS.
- [ ] Commit: `git add src/jobstack/storage/db.py src/jobstack/agent/attempts.py tests/test_storage_db.py && git commit -m "feat: persist AI attempt diagnostics"`.

### Task 2: Complete-request budget

**Files:** Create `src/jobstack/agent/batch.py`; test `tests/test_agent_batch.py`.

- [ ] Write failing tests for `ContextBudget(512_000, 0.85)`, prompt/wrapper inclusion, output reservation, and largest ordered batches.
- [ ] Run `uv run pytest tests/test_agent_batch.py -v`; expect import failure.
- [ ] Implement:

```python
@dataclass(frozen=True)
class ContextBudget:
    context_tokens: int = 512_000
    safety_ratio: float = 0.85

    def fits(self, input_tokens: int, output_tokens: int) -> bool:
        return input_tokens + output_tokens <= int(
            self.context_tokens * self.safety_ratio
        )

def estimate_tokens(text: str) -> int:
    return max(1, (len(text.encode("utf-8")) + 2) // 3)
```

`make_batches(records, system_prompt, custom_prompt, serialize, reserve_output, budget)` recomputes the complete request for each candidate and raises `ValueError` when one record cannot fit alone.
- [ ] Add `run_json_batches`: try once, retry once on request/parse error, then recursively bisect; log every attempt and terminal omission through `record_attempt`; preserve input order and successful halves.
- [ ] Test retry→success, retry→bisect, one-item omission, ordering, and event actions; expect PASS.
- [ ] Commit: `git add src/jobstack/agent tests/test_agent_batch.py && git commit -m "feat: add adaptive AI batching"`.
