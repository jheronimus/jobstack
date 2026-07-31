# Deployment on HTPC

Jobstack on `server.local`: Alpine host, OpenRC service, a direct Python
process under user `agent`, and a Caddy reverse proxy. No containers,
no systemd.

## Host & access

- Server: `server.local` (`192.168.1.151`), Alpine Linux 3.24.
- Shell: `ssh server` (alias in local `~/.ssh/config`, user `user`).
  The `agent` account has no SSH keys; admin runs as `user` and is
  escalated with `doas -n` (no `sudo`, no `rsync` on the box).

## Layout

The init script and its overrides are versioned in the repo
(`deploy/openrc/`) and installed to:

| Path | Purpose |
|---|---|
| `/home/user/.local/src/jobstack` | Code checkout, `agent`-owned, `.venv` inside |
| `/home/user/.config/jobstack` | Config (`telegram.session`, etc.) |
| `/home/user/.local/share/jobstack` | Data (`jobstack.db`, backups, `headhunter/`) |
| `/var/log/jobstack/jobstack.log` | Service stdout |
| `/var/log/jobstack/jobstack.err` | Service stderr |
| `/etc/init.d/jobstack` | Init script (source `deploy/openrc/jobstack.initd`) |
| `/etc/conf.d/jobstack` | Overrides: user, paths, host, port (source `deploy/openrc/jobstack.confd`) |

The service runs the app directly:

```
$JOBSTACK_DIR/.venv/bin/python $JOBSTACK_DIR/deploy/openrc/jobstack_entrypoint.py
```

`deploy/openrc/jobstack_entrypoint.py` runs migrations, then starts
FastAPI/uvicorn. The venv is a plain `python3 -m venv` (Python 3.14);
deps install from `requirements.txt` with pip. `Dockerfile` and
`deploy/podman/` are an unused alternative.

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

## Update & deploy procedure

From the repository root on the dev machine:

1. **Back up the live DB and snapshot row counts** (online SQLite backup,
   safe while running). Helpers on the box:
   `/home/user/backup_live.py` and `/home/user/preflight.py`:

   ```sh
   ssh server "doas -n /home/user/.local/src/jobstack/.venv/bin/python /home/user/backup_live.py"
   ```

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

3. **Install init script / service config** when `deploy/openrc/` changed:

   ```sh
   ssh server "doas -n sh -c 'cp /home/user/.local/src/jobstack/deploy/openrc/jobstack.initd /etc/init.d/jobstack && chmod 0755 /etc/init.d/jobstack && cp /home/user/.local/src/jobstack/deploy/openrc/jobstack.confd /etc/conf.d/jobstack && chmod 0644 /etc/conf.d/jobstack'"
   ```

4. **Update dependencies** if `pyproject.toml`/`requirements.txt` changed:

   ```sh
   ssh server "doas -n sh -c '/home/user/.local/src/jobstack/.venv/bin/pip install -r /home/user/.local/src/jobstack/requirements.txt && chown -R agent:agent /home/user/.local/src/jobstack/.venv'"
   ```

5. **Preflight migrations on a copy of the DB** (recommended). Point
   `preflight.py` at the step-1 backup; it fails on any count change:

   ```sh
   ssh server "doas -n /home/user/.local/src/jobstack/.venv/bin/python /home/user/preflight.py /home/user/.local/share/jobstack/jobstack.db.pre-sqlfiles-<TIMESTAMP>"
   ```

6. **Restart** and **verify**:

   ```sh
   ssh server "doas -n rc-service jobstack restart"
   ssh server "doas -n sh -c 'tail -20 /var/log/jobstack/jobstack.err'"
   curl -s -o /dev/null -w '%{http_code}\n' http://server.local/jobstack/
   ```

   Re-run step 1 and compare counts with the pre-deploy snapshot to
   confirm no data was lost.

## Troubleshooting

- The app does not exit promptly on SIGTERM (its graceful shutdown hangs,
  e.g. on the Telegram client). The init script sets
  `retry="SIGTERM/20/SIGKILL/5"`, so restart escalates to SIGKILL after
  20 s and always completes. SQLite WAL mode makes the forced kill safe.
