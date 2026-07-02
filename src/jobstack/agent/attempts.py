"""Persistent diagnostics for AI requests and retries."""

from __future__ import annotations

import json
import re
import sqlite3
from dataclasses import dataclass
from datetime import datetime, timezone

_SECRET_RE = re.compile(
    r"(?i)(authorization\s*:\s*(?:bearer\s+)?|api_key\s*=\s*)\S+"
)
_TEXT_LIMIT = 2000


def _sanitize(value: str | None) -> str | None:
    if value is None:
        return None
    return _SECRET_RE.sub(r"\1[redacted]", value)[:_TEXT_LIMIT]


@dataclass(frozen=True)
class AttemptEvent:
    """One observable AI call outcome."""

    run_id: int
    stage: str
    batch_id: str
    attempt: int
    fingerprints: list[str]
    item_count: int
    input_tokens: int
    reserved_output_tokens: int
    duration_ms: int
    reason: str | None
    action: str
    outcome: str
    error_type: str | None = None
    error_message: str | None = None
    response_excerpt: str | None = None
    repaired_fields: list[str] | None = None

    def as_row(self) -> tuple[object, ...]:
        """Return values in the database column order."""
        return (
            self.run_id,
            self.stage,
            self.batch_id,
            self.attempt,
            json.dumps(self.fingerprints),
            self.item_count,
            self.input_tokens,
            self.reserved_output_tokens,
            self.duration_ms,
            self.reason,
            self.action,
            self.outcome,
            self.error_type,
            _sanitize(self.error_message),
            _sanitize(self.response_excerpt),
            json.dumps(self.repaired_fields or []),
            datetime.now(timezone.utc).isoformat(),
        )


def record_attempt(conn: sqlite3.Connection, event: AttemptEvent) -> None:
    """Persist one attempt immediately so crashes do not erase retry history."""
    conn.execute(
        """
        INSERT INTO ai_attempts (
            run_id, stage, batch_id, attempt, fingerprints_json, item_count,
            input_tokens, reserved_output_tokens, duration_ms, reason, action,
            outcome, error_type, error_message, response_excerpt,
            repaired_fields_json, created_at
        ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
        """,
        event.as_row(),
    )
    conn.commit()
