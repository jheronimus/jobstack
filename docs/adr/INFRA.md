# Infrastructure & Deployment

## Problem

Cloud-hosted applicant pipelines require API keys, monthly cloud server bills, and complex ingress setups for local LLM routing.

## Solution

Jobstack is deployed as a lightweight, 100% self-hosted system on `server.local`:

1. **Host Environment**:
   - Runs in a minimal Docker container (`deploy/Dockerfile`) with host networking (`network_mode: host`).
   - Development and MCP workflows operate inside Distrobox (`devbox`, port 2223).

2. **Persistence & Shared Volumes**:
   - Data directory: `/home/user/.local/share/jobstack` mounted to `/var/lib/jobstack`.
   - SQLite database (`jobstack.db`) runs with `WAL` mode (`PRAGMA journal_mode = WAL`) and busy timeouts for safe concurrent multi-reader access.
   - Session store: `/home/user/.config/jobstack` mounted to `/etc/jobstack` (holds `telegram.session`).

3. **In-Container Local AI Stack**:
   - `deploy/entrypoint.sh` starts `llama-server` in router mode on `127.0.0.1:8081` with models in `/var/lib/jobstack/models`:
     - `laya`: Decision / System 1 NLI model.
     - `qwen`: Qwen 3.5 0.8B System 2 extraction and ranking model.
   - The Go daemon starts on `0.0.0.0:8000` exposing WebUI and background ticker loop.

4. **Taskfile Operations (`Taskfile.yml`)**:
   - `task validate`: Full verification gate (`go test ./...` + `go vet ./...`).
   - `task build`: Compiles Linux AMD64 binary.
   - `task deploy`: Builds and ships binary to container mount on `server`, restarts daemon.
   - `task status`: Checks container health and HTTP status API on `server`.
