# Deployment on HTPC

Jobstack on `server.local`: Alpine host, OpenRC service, a Podman container
under user `agent`, and a Caddy reverse proxy. No .venv, no chown-per-deploy.

## Host & access

- Server: `server.local` (`192.168.1.151`), Alpine Linux 3.24.
- Shell: `ssh server` (alias in local `~/.ssh/config`, user `user`).
  The `agent` account has no SSH keys; admin runs as `user` and is
  escalated with `doas -n` (no `sudo`, no `rsync` on the box).

## Layout

| Path | Purpose |
|---|---|
| `/home/user/.local/src/jobstack` | Code checkout for building the container image |
| `/home/user/.config/jobstack` | Config (`.env`, `telegram.session`) — mounted at `/etc/jobstack` |
| `/home/user/.local/share/jobstack` | Data (`jobstack.db`, `headhunter/`, backups) — mounted at `/var/lib/jobstack` |
| `/etc/init.d/jobstack` | Init script — thin Podman wrapper (source `deploy/openrc/jobstack.initd`) |
| `/etc/conf.d/jobstack` | Overrides (source `deploy/openrc/jobstack.confd`) |

The container image is `localhost/jobstack:latest`. It includes
python:3.14-slim, all pip deps, Firefox, and the app source — no host-level
.venv or pip management.

## Web access

Caddy on port 80 proxies `/jobstack*` to `127.0.0.1:8000`; the app also
listens on `0.0.0.0:8000`.

- WebUI: `http://server.local/jobstack/`
- Direct: `http://server.local:8000/`

## Service management

```sh
ssh server "doas -n rc-service jobstack status"    # status
ssh server "doas -n rc-service jobstack restart"   # restart
```

Restart calls `podman stop jobstack && podman rm -f jobstack`, then
`podman run -d`. The initd sets `retry="SIGTERM/20/SIGKILL/5"` in the
old .venv scheme; Podman's native `-t 10` stop timeout replaces it.

Logs: `podman logs jobstack` (stdout + stderr of the container).

## Update & deploy procedure

From the repository root on the dev machine:

1. **Push changes** so the server can pull or sync the repo.

2. **Sync the code** (no rsync; `tar` over SSH). On macOS use
   `COPYFILE_DISABLE=1 --no-xattrs` to avoid AppleDouble `._*` junk:

   ```sh
   COPYFILE_DISABLE=1 tar --no-xattrs -czf - \
     --exclude='.git' --exclude='.venv' --exclude='*.db' \
     --exclude='__pycache__' --exclude='*.pyc' \
     --exclude='.mypy_cache' --exclude='.pytest_cache' --exclude='.ruff_cache' \
     . | ssh server "doas -n tar xzf - -C /home/user/.local/src/jobstack \
       && doas -n chown -R agent:agent /home/user/.local/src/jobstack"
   ```

3. **Build the container image** on the server:

   ```sh
   ssh server "doas -n podman build -t jobstack:latest /home/user/.local/src/jobstack"
   ```

4. **Install init script / service config** when `deploy/openrc/` changed:

   ```sh
   ssh server "doas -n sh -c 'cp /home/user/.local/src/jobstack/deploy/openrc/jobstack.initd /etc/init.d/jobstack && chmod 0755 /etc/init.d/jobstack && cp /home/user/.local/src/jobstack/deploy/openrc/jobstack.confd /etc/conf.d/jobstack && chmod 0644 /etc/conf.d/jobstack'"
   ```

5. **Restart** and **verify**:

   ```sh
   ssh server "doas -n rc-service jobstack restart"
   curl -s -o /dev/null -w '%{http_code}\n' http://server.local/jobstack/
   ```

## Troubleshooting

- Container logs: `ssh server "doas -n podman logs jobstack"`
- Shell inside the container: `ssh server "doas -n podman exec -it jobstack sh"`
- `podman stop -t 10` gives the app 10 s to shut down gracefully.
  If the init script reports "Container exists but not running" the stop
  failed; run `podman rm -f jobstack` and restart.
