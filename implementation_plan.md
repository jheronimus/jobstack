# Remove LinkedIn functionality

## User Review Required
> [!IMPORTANT]
> LinkedIn support will be removed from runtime settings, scheduler/manual runs, setup flow, auth status, collectors, packaging, and dashboard UI. Existing persisted settings/checkpoints may retain ignored `linkedin` JSON keys because Pydantic ignores extras.

## Open Questions
- [x] User explicitly requested commit, push, and deploy to server.local.

## Proposed Changes
### Runtime models and scheduling
#### MODIFY src/entities.py
- Remove LinkedIn source enum, settings model, scheduler job, HH-to-LinkedIn import, and env proxy handling.
#### MODIFY src/orchestrator/state.py, src/orchestrator/scheduler.py, src/orchestrator/dispatch.py
- Remove LinkedIn task, schedule lookup, scheduled job, manual dispatch, and collector import.

### Setup and dashboard
#### MODIFY src/webui/state.py, src/webui/admin_routes.py, src/webui/dashboard.py, src/webui/setup.py, src/webui/setup_routes.py
- Remove LinkedIn auth cache, setup status, cookie validators/routes, component endpoint, and dashboard status context.
#### MODIFY src/webui/templates/admin.html, src/webui/templates/setup.html
- Remove LinkedIn auth/status/settings UI and related JS.

### Source files and packaging
#### DELETE src/linkedin/
- Remove LinkedIn auth, retrieval, and parsing package.
#### MODIFY src/paths.py, pyproject.toml
- Remove LinkedIn runtime paths and package entry.

### Tests
#### MODIFY tests
- Update tests for scheduler/settings/setup without LinkedIn.

## Verification Plan
### Automated Tests
- `uv run make validate`
### Manual Verification
- Search for remaining LinkedIn runtime references.
- Commit, push, deploy to `server.local` using existing deploy scripts/docs.
