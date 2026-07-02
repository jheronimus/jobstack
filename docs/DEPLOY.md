# Deployment on HTPC

This document describes how Jobstack is deployed, updated, and managed on `server.local`.

## Architecture & Layout

- **Server**: `server.local` (running Debian 13 "trixie" and Python 3.13.5).
- **Service User**: `agent` (all processes run as `agent` from `/home/user`).
- **Paths**:
  - Code/virtualenv: `/home/user/.local/src/jobstack`
  - Config: `/home/user/.config/jobstack` (contains `telegram.session` etc.)
  - Data: `/home/user/.local/share/jobstack` (contains SQLite `jobstack.db`, log files, and active session files)
  - Env vars: `/home/user/.local/src/jobstack/.env`

## Service Management

The system daemon runs as a systemd service:
- Unit file: `/etc/systemd/system/jobstack.service`
- Check service status:
  ```sh
  ssh agent@server.local "systemctl status jobstack.service"
  ```
- View service logs:
  ```sh
  ssh agent@server.local "journalctl -u jobstack.service -n 50 -f"
  ```
- Logs are also output to:
  - `/home/user/.local/share/jobstack/jobstack.out`
  - `/home/user/.local/share/jobstack/jobstack.err`

## Web Access

The Admin WebUI is exposed on `http://server.local/jobstack/`.
- Reverse Proxy: `lighttpd` handles SSL/port bindings and proxies requests to port `8000` via `/etc/lighttpd/routes.conf`.
- Backend settings: `JOBSTACK_PORT=8000`, `JOBSTACK_ROOT_PATH=/jobstack`.

## Update & Deploy Procedure

Updates are executed from the local development machine using SSH. The developer user (`user`) has passwordless `sudo` privileges on `server.local`, which is required to sync code and restart the systemd service.

Execute the following commands from the repository root:

1. **Stage files to the remote server**:
   ```sh
   rsync -az --exclude '.venv' --exclude '*.db' ./ server.local:/tmp/jobstack-release/
   ```

2. **Publish the release and restart the service**:
   ```sh
   ssh server.local '
     sudo rsync -a --delete /tmp/jobstack-release/ /home/user/.local/src/jobstack/ && \
     sudo chown -R agent:agent /home/user/.local/src/jobstack && \
     sudo -u agent /home/user/.local/src/jobstack/.venv/bin/python -c "
from jobstack.storage.db import get_connection, run_migrations
from jobstack.settings import DB_PATH
c = get_connection(DB_PATH)
run_migrations(c)
c.close()
" && \
     sudo systemctl restart jobstack.service
   '
   ```

3. **Verify the service status**:
   ```sh
   ssh agent@server.local "systemctl is-active jobstack.service"
   ```
