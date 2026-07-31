"""Schedule CRUD route and helpers."""

from __future__ import annotations

from typing import Any

import aiosqlite
from fastapi import APIRouter, HTTPException, Request
from pydantic import BaseModel

from jobstack.server.dashboard import get_next_run_label
from jobstack.server.jobs import get_job_spec, valid_kinds
from jobstack.server.scheduler import cron_expression

router = APIRouter()


class ScheduleUpdate(BaseModel):
    """Request body for updating a job schedule."""

    run_at: str
    repeat_hours: int | None = None


@router.post("/admin/schedule/{kind}")
async def update_schedule(
    request: Request, kind: str, body: ScheduleUpdate
) -> dict[str, Any]:
    """Update job schedule and return next run time."""
    if kind not in valid_kinds():
        raise HTTPException(status_code=400, detail="Invalid job kind")

    spec = get_job_spec(kind)
    col_run_at = f"{kind}_run_at"
    col_repeat = f"{kind}_repeat_hours"

    db_path = request.app.state.db_path
    async with aiosqlite.connect(db_path, timeout=5.0) as db:
        await db.execute(
            f"UPDATE global_settings SET {col_run_at} = ?, {col_repeat} = ? "
            "WHERE id = 1;",
            (body.run_at, body.repeat_hours),
        )
        await db.commit()

    spec.schedule_changed.set()

    cron_expr = cron_expression(body.run_at, body.repeat_hours)
    return {
        "status": "success",
        "next_run_label": get_next_run_label(cron_expr),
        "run_at": body.run_at,
        "repeat_hours": body.repeat_hours or "",
    }
