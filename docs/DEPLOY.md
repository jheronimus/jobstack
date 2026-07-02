# Deployment on HTPC

This document describes how Jobstack is containerized and deployed on `server.local` using rootless Podman.

## Architecture & Layout

- **Server**: `server.local` (running Debian 13 "trixie").
- **Service User**: `agent` (non-root).
- **Engine**: Podman 5.4+ (rootless, maps UID 0 inside the container to the host `agent` user).
- **Paths on Host**:
  - Code root: `/home/user/.local/src/jobstack`
  - Config: `/home/user/.config/jobstack` (contains `telegram.session` etc.)
  - Data: `/home/user/.local/share/jobstack` (contains SQLite `jobstack.db`, log files, and active session files)
  - Env vars: `/home/user/.local/src/jobstack/.env`
- **Volume Mounts**:
  - Host `/home/user/.config/jobstack` -> `/etc/jobstack:Z` (Config)
  - Host `/home/user/.local/share/jobstack` -> `/var/lib/jobstack:Z` (Data)

## Service Management

The container is managed as a systemd user service under `agent` user session:
- Unit file: `/home/user/.config/systemd/user/jobstack.service`
- Check service status:
  ```sh
  ssh agent@server.local "systemctl --user status jobstack.service"
  ```
- View service logs:
  ```sh
  ssh agent@server.local "journalctl --user -u jobstack.service -n 50 -f"
  ```
- Restart the service (no `sudo` required):
  ```sh
  ssh agent@server.local "systemctl --user restart jobstack.service"
  ```

## Web Access

The Admin WebUI is exposed on `http://server.local/jobstack/`.
- Reverse Proxy: `lighttpd` handles SSL/port bindings and proxies requests to port `8000` via `/etc/lighttpd/routes.conf`.
- Container exposes port `8000`.

## Update & Deploy Procedure

Updates are executed from the local development machine using SSH/rsync. Since all processes run as a rootless user container, no `sudo` privileges are needed for deployment or management.

Execute the following commands from the repository root:

1. **Stage files to the remote server**:
   ```sh
   rsync -az --exclude '.venv' --exclude '*.db' ./ agent@server.local:/home/user/.local/src/jobstack/
   ```

2. **Rebuild the container image**:
   ```sh
   ssh agent@server.local "podman build -t jobstack /home/user/.local/src/jobstack"
   ```

3. **Restart the systemd user service**:
   ```sh
   ssh agent@server.local "systemctl --user restart jobstack.service"
   ```

4. **Verify the service status**:
   ```sh
   ssh agent@server.local "systemctl --user is-active jobstack.service"
   ```
