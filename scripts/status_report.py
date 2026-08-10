#!/usr/bin/env python3
"""Render a compact status report from the three jobstack status JSON files.

Reads /tmp/js_status.json, /tmp/js_personal.json, /tmp/js_jobs.json produced
by the `just status` recipe and prints the same integration and per-job status
lines the WebUI dashboard shows.

Usage:
    python3 scripts/status_report.py
"""

from __future__ import annotations

import json


def _load(path: str, fallback: dict) -> dict:
    try:
        with open(path) as f:
            data = json.load(f)
        return data if isinstance(data, dict) else fallback
    except Exception:
        return fallback


def status_line(name: str, ok: bool, msg: str) -> None:
    mark = "OK " if ok else "ERR"
    print(f"{name:<28} [{mark}] {msg}")


def main() -> None:
    s = _load(
        "/tmp/js_status.json",
        {
            "ai": {"ok": False, "message": "unreachable"},
            "telegram": {"ok": False, "message": "unreachable"},
        },
    )
    status_line("AI Gateway", bool(s["ai"]["ok"]), s["ai"]["message"])
    status_line("Telegram client", bool(s["telegram"]["ok"]), s["telegram"]["message"])

    p = _load("/tmp/js_personal.json", {"hh": {"ok": False, "message": "unreachable"}})
    status_line("Headhunter", bool(p["hh"]["ok"]), p["hh"]["message"])

    print()
    print("== Scheduler jobs ==")
    j = _load("/tmp/js_jobs.json", {"shared": [], "me": []})
    for group, jobs in (("shared", j["shared"]), ("me", j["me"])):
        for job in jobs:
            ok = job.get("status") != "failed"
            detail = f"{job.get('status')}: {job.get('message', '')}"
            if job.get("next_run"):
                detail += f" | next {job['next_run']}"
            status_line(job.get("label", group), ok, detail)


if __name__ == "__main__":
    main()
