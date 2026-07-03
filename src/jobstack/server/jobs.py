"""Single registry of scheduled job specifications.

The registry is the one place that defines a job kind, its runnable adapter,
its run-log table, scheduling event, dashboard presentation, and whether it
fires once or once per approved user. All other server modules consume it
instead of duplicating dispatch tables or job metadata.
"""

from __future__ import annotations

import asyncio
from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from jobstack.server.runners import (
    run_collection_in_background,
    run_hh_collection_in_background,
    run_hh_raise_in_background,
    run_hh_refresh_in_background,
    run_pipeline_in_background,
)


@dataclass(frozen=True)
class JobSpec:
    """Description of one scheduled job kind."""

    kind: str
    label: str
    description: str
    run_table: str
    runner: Callable[[int, Path], Awaitable[None]]
    personal: bool
    schedule_changed: asyncio.Event
    success_key: str
    success_fmt: str
    default_run_at: str
    default_repeat_hours: int | None = None


JOBS: tuple[JobSpec, ...] = (
    JobSpec(
        kind="collection",
        label="Telegram Collection",
        description="Fetch raw job posts from configured Telegram channels",
        run_table="collection_runs",
        runner=run_collection_in_background,
        personal=False,
        schedule_changed=asyncio.Event(),
        success_key="posts_collected",
        success_fmt="Collected {} posts",
        default_run_at="09:00",
        default_repeat_hours=None,
    ),
    JobSpec(
        kind="hh_collection",
        label="Headhunter Collection",
        description="Fetch raw jobs from configured Headhunter search queries",
        run_table="hh_collection_runs",
        runner=run_hh_collection_in_background,
        personal=True,
        schedule_changed=asyncio.Event(),
        success_key="jobs_collected",
        success_fmt="Collected {} jobs",
        default_run_at="08:00",
        default_repeat_hours=None,
    ),
    JobSpec(
        kind="pipeline",
        label="Digest Pipeline",
        description="Classify new posts and deliver daily digest",
        run_table="pipeline_runs",
        runner=run_pipeline_in_background,
        personal=True,
        schedule_changed=asyncio.Event(),
        success_key="ads_processed",
        success_fmt="Processed {} ads",
        default_run_at="10:00",
        default_repeat_hours=None,
    ),
    JobSpec(
        kind="hh_raise",
        label="Headhunter Resume Raise",
        description="Click 'Поднять в поиске' to bump resume visibility",
        run_table="hh_raise_runs",
        runner=run_hh_raise_in_background,
        personal=True,
        schedule_changed=asyncio.Event(),
        success_key="resumes_raised",
        success_fmt="Raised {} times",
        default_run_at="07:00",
        default_repeat_hours=None,
    ),
    JobSpec(
        kind="hh_refresh",
        label="Headhunter Activity Refresh",
        description="Simulate activity visits to keep score at 100%",
        run_table="hh_refresh_runs",
        runner=run_hh_refresh_in_background,
        personal=True,
        schedule_changed=asyncio.Event(),
        success_key="pages_visited",
        success_fmt="Visited {} pages",
        default_run_at="12:00",
        default_repeat_hours=None,
    ),
)

_JOBS_BY_KIND: dict[str, JobSpec] = {job.kind: job for job in JOBS}


def valid_kinds() -> frozenset[str]:
    """Return the set of known scheduled job kind names."""
    return frozenset(_JOBS_BY_KIND)


def get_job_spec(kind: str) -> JobSpec:
    """Return the JobSpec for *kind*; raise KeyError if unknown."""
    return _JOBS_BY_KIND[kind]


def schedule_changed_event(kind: str) -> asyncio.Event:
    """Return the schedule-change event for *kind*."""
    return get_job_spec(kind).schedule_changed


def as_row_context(spec: JobSpec, settings: dict[str, Any]) -> dict[str, Any]:
    """Return dashboard row inputs resolved from settings and spec defaults."""
    return {
        "kind": spec.kind,
        "label": spec.label,
        "description": spec.description,
        "run_at": settings.get(f"{spec.kind}_run_at", spec.default_run_at),
        "repeat_hours": settings.get(
            f"{spec.kind}_repeat_hours", spec.default_repeat_hours
        ),
        "success_key": spec.success_key,
        "success_fmt": spec.success_fmt,
        "run_table": spec.run_table,
        "personal": spec.personal,
    }
