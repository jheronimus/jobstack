set shell := ["bash", "-uc"]

# Show available commands
default:
    @just --list

# Deploy configuration lives in deploy.cfg (gitignored, copied from
# deploy_sample.cfg). Missing keys fall back to the placeholder defaults.
set dotenv-filename := "deploy.cfg"

# SSH host alias from ~/.ssh/config
remote := env("DEPLOY_REMOTE", "my-host")

# User owning the jobstack dirs on the host. Created as uid 1001 by
# `just setup`; the SSH user only needs passwordless doas/sudo.
deploy_user := env("DEPLOY_USER", "agent")

# Remote directory holding the code checkout
remote_src := env("DEPLOY_REMOTE_SRC", "/home/user/.local/src/jobstack")

# Container name of the running jobstack container
container := env("DEPLOY_CONTAINER", "jobstack")

# Container image registry/repository built and pushed by CI to GHCR
image := env("DEPLOY_IMAGE", "ghcr.io/jheronimus/jobstack")

# GitHub username used to log into GHCR on the deploy host
ghcr_user := env("DEPLOY_GHCR_USER", "jheronimus")

# WebUI URL to verify after restart
deploy_url := env("DEPLOY_URL", "http://my-host.local/jobstack/")

# Host directories mounted into the container (config holds the Telegram
# session, data holds the SQLite database).
config_dir := env("DEPLOY_CONFIG_DIR", "/home/user/.config/jobstack")
data_dir := env("DEPLOY_DATA_DIR", "/home/user/.local/share/jobstack")

# Verify code meets CRAP complexity score threshold
crap-check:
    uv run python scripts/crap_gate.py

# Run all code quality checks in sequence. crap-check runs last because it
# needs coverage.json produced by the pytest step below.
validate:
    uv run ruff check src scripts tests
    uv run ruff format --check src scripts tests
    uv run mypy src tests
    uv run vulture
    uv run pylint --disable=all --enable=duplicate-code --recursive=y src/
    uv run pytest --cov=src --cov-report=json --cov-report=term tests/
    uv run sqlfluff lint src/jobstack/sql
    just crap-check
    @echo "All quality checks passed successfully!"

# Setup local development environment and point Git at the tracked pre-push
# hook (core.hooksPath keeps the hook read straight from the working tree,
# so no copy is needed and edits to scripts/hooks/pre-push take effect
# immediately). Run once per clone.
init:
    uv sync
    @git config core.hooksPath scripts/hooks
    @echo "Git pre-push hook configured successfully!"

# One-time host provisioning: install docker and Caddy so the WebUI is
# served at the DEPLOY_URL path, then run the jobstack container with
# docker's restart policy (no per-host init script to maintain).
# Auto-detects the distro and ends by running `just update` to pull and
# start the current image. Run this interactively; it may prompt for
# sudo/doas on the remote host.
setup:
    #!/bin/bash
    set -euo pipefail
    : "${DEPLOY_GHCR_PAT:?DEPLOY_GHCR_PAT is not set in deploy.cfg}"
    os="$(ssh {{ remote }} "sed -n 's/^ID=//p' /etc/os-release | tr -d '\"'")"
    case "$os" in
      alpine) esc="doas"; script="alpine.sh" ;;
      debian|ubuntu) esc="sudo"; script="debian.sh" ;;
      *) echo "unsupported distro: $os" >&2; exit 1 ;;
    esac
    host="$(printf '%s' '{{ deploy_url }}' | sed -E 's#^https?://##; s#/.*##')"
    ssh {{ remote }} "mkdir -p ~/jobstack-setup"
    COPYFILE_DISABLE=1 tar --no-xattrs -czf - --exclude='.DS_Store' deploy/ \
      | ssh {{ remote }} "tar xzf - -C ~/jobstack-setup"
    ssh -t {{ remote }} "$esc sh ~/jobstack-setup/deploy/setup/$script '$host' '{{ remote_src }}' ~/jobstack-setup"
    echo "Provisioning done; deploying current image..."
    just update

# Deploy the CI-built image (latest, or a pinned TAG) to the host: sync
# deploy/, ensure .env, log into GHCR, pull, recreate the container and
# prune dangling images, then verify the WebUI. The container runs with
# --restart unless-stopped, so docker alone keeps it alive across reboots.
update TAG='latest':
    #!/bin/bash
    set -euo pipefail
    : "${DEPLOY_GHCR_PAT:?DEPLOY_GHCR_PAT is not set in deploy.cfg}"
    os="$(ssh {{ remote }} "sed -n 's/^ID=//p' /etc/os-release | tr -d '\"'")"
    esc="sudo"
    if [ "$os" = "alpine" ]; then esc="doas"; fi
    image_ref="{{ image }}:{{ TAG }}"
    ssh {{ remote }} "$esc -n mkdir -p {{ remote_src }}"
    COPYFILE_DISABLE=1 tar --no-xattrs -czf - --exclude='.DS_Store' deploy/ \
      | ssh {{ remote }} "$esc -n tar xzf - -C {{ remote_src }} \
          && $esc -n chown -R {{ deploy_user }}:{{ deploy_user }} {{ remote_src }}"
    ssh {{ remote }} "$esc -n cp -n {{ remote_src }}/deploy/env.example {{ remote_src }}/.env"
    ssh {{ remote }} "$esc -n chown {{ deploy_user }}:{{ deploy_user }} {{ remote_src }}/.env && $esc -n chmod 600 {{ remote_src }}/.env"
    printf '%s' "$DEPLOY_GHCR_PAT" | ssh {{ remote }} "$esc -n docker login ghcr.io -u {{ ghcr_user }} --password-stdin"
    ssh {{ remote }} "$esc -n docker pull \"$image_ref\""
    ssh {{ remote }} "$esc -n docker rm -f {{ container }} 2>/dev/null || true"
    ssh {{ remote }} "$esc -n docker run -d --name {{ container }} --restart unless-stopped \
        --user 1001:1001 \
        --env-file {{ remote_src }}/.env \
        -e JOBSTACK_ROOT_PATH=/jobstack \
        -e TELEGRAM_SESSION_PATH=/etc/jobstack/telegram.session \
        -v {{ config_dir }}:/etc/jobstack \
        -v {{ data_dir }}:/var/lib/jobstack \
        -p 8000:8000 \
        \"$image_ref\""
    ssh {{ remote }} "$esc -n docker image prune -f" || true
    for _ in $(seq 1 30); do
      if curl -sf -o /dev/null {{ deploy_url }}; then
        echo "WebUI is up"
        exit 0
      fi
      sleep 2
    done
    echo "TIMEOUT: WebUI never came up after restart" >&2
    exit 1

# Authorize the Telegram user session via QR login, entirely on the deploy
# host. Runs the QR auth script inside a throwaway container that mounts the
# host config dir, so the session is written straight into
# TELEGRAM_SESSION_PATH on the host — no session file is ever created on the
# laptop. Scan the printed QR with the phone's Telegram app (account used for
# channel retrieval); no login codes are involved. The service is restarted
# and the Telegram status endpoint verified afterwards.
auth TAG='latest':
    #!/bin/bash
    set -euo pipefail
    os="$(ssh {{ remote }} "sed -n 's/^ID=//p' /etc/os-release | tr -d '\"'")"
    esc="sudo"
    if [ "$os" = "alpine" ]; then esc="doas"; fi
    image_ref="{{ image }}:{{ TAG }}"
    ssh {{ remote }} "$esc -n docker stop {{ container }} || true"
    ssh -t {{ remote }} "$esc docker run --rm -it \
        --user 1001:1001 \
        --env-file {{ remote_src }}/.env \
        -v {{ config_dir }}:/etc/jobstack \
        -e TELEGRAM_SESSION_PATH=/etc/jobstack/telegram.session \
        --entrypoint python \
        \"$image_ref\" deploy/scripts/qr_auth.py"
    ssh {{ remote }} "$esc -n docker start {{ container }}"
    for _ in $(seq 1 30); do
      if ssh {{ remote }} "$esc -n curl -sf -m 5 http://127.0.0.1:8000/jobstack/api/status" \
          | grep -q '"telegram":{"ok":true'; then
        echo "Telegram session authorized and live"
        exit 0
      fi
      sleep 2
    done
    echo "TIMEOUT: Telegram session did not come up after restart" >&2
    exit 1

# Show service status on the deploy host plus the same integration and
# per-job statuses the dashboard renders, so a quick check surfaces
# failures instead of only reporting "the service is up".
status:
    #!/bin/bash
    os="$(ssh {{ remote }} "sed -n 's/^ID=//p' /etc/os-release | tr -d '\"'")"
    esc="sudo"
    if [ "$os" = "alpine" ]; then esc="doas"; fi
    echo "== Container =="
    ssh {{ remote }} "$esc -n docker ps -a --filter name={{ container }}"
    echo
    base="http://127.0.0.1:8000/jobstack/api"
    ssh {{ remote }} "$esc -n curl -sf -m 10 $base/status" 2>/dev/null > /tmp/js_status.json || echo '{"ai":{"ok":false,"message":"unreachable"},"telegram":{"ok":false,"message":"unreachable"}}' > /tmp/js_status.json
    ssh {{ remote }} "$esc -n curl -sf -m 10 $base/jobs-status" 2>/dev/null > /tmp/js_jobs.json || echo '{"shared":[],"me":[]}' > /tmp/js_jobs.json
    uv run python scripts/status_report.py
    rm -f /tmp/js_status.json /tmp/js_jobs.json
# Tail container logs on the deploy host
logs:
    #!/bin/bash
    os="$(ssh {{ remote }} "sed -n 's/^ID=//p' /etc/os-release | tr -d '\"'")"
    esc="sudo"
    if [ "$os" = "alpine" ]; then esc="doas"; fi
    ssh {{ remote }} "$esc -n docker logs --tail=50 {{ container }}"

# Open an interactive shell inside the running jobstack container
ssh:
    #!/bin/bash
    os="$(ssh {{ remote }} "sed -n 's/^ID=//p' /etc/os-release | tr -d '\"'")"
    esc="sudo"
    if [ "$os" = "alpine" ]; then esc="doas"; fi
    ssh -t {{ remote }} "$esc docker exec -it {{ container }} sh"
