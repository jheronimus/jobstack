"""Schedule CRUD route and helpers."""

from __future__ import annotations

from typing import Any

import aiosqlite
from fastapi import APIRouter, HTTPException
from pydantic import BaseModel

from jobstack.server.collection_schedule import cron_expression
from jobstack.server.dashboard import get_next_run_label
from jobstack.server.runners import COLLECTION_SCHEDULE_CHANGED
from jobstack.settings import DB_PATH

router = APIRouter()

VALID_KINDS = frozenset(
    {"collection", "pipeline", "hh_collection", "hh_raise", "hh_refresh"}
)


class ScheduleUpdate(BaseModel):
    run_at: str
    repeat_hours: int | None = None


@router.post("/admin/schedule/{kind}")
async def update_schedule(kind: str, body: ScheduleUpdate) -> dict[str, Any]:
    """Update job schedule and return next run time."""
    if kind not in VALID_KINDS:
        raise HTTPException(status_code=400, detail="Invalid job kind")

    col_run_at = f"{kind}_run_at"
    col_repeat = f"{kind}_repeat_hours"

    async with aiosqlite.connect(DB_PATH) as db:
        await db.execute(
            f"UPDATE global_settings SET {col_run_at} = ?, {col_repeat} = ? "
            "WHERE id = 1;",
            (body.run_at, body.repeat_hours),
        )
        await db.commit()

    if kind == "collection":
        COLLECTION_SCHEDULE_CHANGED.set()

    cron_expr = cron_expression(body.run_at, body.repeat_hours)
    return {
        "status": "success",
        "next_run_label": get_next_run_label(cron_expr),
        "run_at": body.run_at,
        "repeat_hours": body.repeat_hours or "",
    }
