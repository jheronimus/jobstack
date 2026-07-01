# Changes Summary
- Removed LinkedIn source enum/settings/scheduler config.
- Removed LinkedIn scheduled/manual task dispatch.
- Removed LinkedIn auth cache, setup cookie flow, dashboard auth/status/settings UI, and related JavaScript.
- Deleted `src/linkedin/`.
- Removed LinkedIn paths and packaging entry.
- Updated tests for the remaining five scheduled jobs.

# Validation Results
- `uv run make validate` passed.
- `uv run vulture src tests` still reports pre-existing test dead-code warnings unrelated to this change.
- `rg -n "linkedin|LinkedIn|COLLECT_LINKEDIN|collect_linkedin|LINKEDIN" src tests pyproject.toml README.md .env.example deploy Makefile` found no runtime references.
- Commit: `a330408 Remove LinkedIn integration`.
- Pushed `main` to `origin`.
- Deployed to `server.local` under `/home/user/.local/src/jobstack` and restarted `jobstack`.
- Remote health check passed: `{"ok":true,"version":"2.0.0"}`.
