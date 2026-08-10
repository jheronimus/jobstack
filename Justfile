set shell := ["bash", "-uc"]

# Show available commands
default:
    @just --list

# Deploy configuration lives in deploy.cfg (gitignored, copied from
# deploy_sample.cfg). Missing keys fall back to the placeholder defaults.
set dotenv-filename := "deploy.cfg"

# SSH host alias from ~/.ssh/config
remote := env("DEPLOY_REMOTE", "my-host")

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

# Lint Python code using Ruff
lint:
    uv run ruff check src scripts tests

# Check code formatting using Ruff
fmt-check:
    uv run ruff format --check src scripts tests

# Run static type checking using Mypy
typecheck:
    uv run mypy src tests

# Scan for dead/unused code using Vulture
dead-code:
    uv run vulture

# Scan for duplicate code blocks using Pylint similarities detector
duplicate-check:
    uv run pylint --disable=all --enable=duplicate-code --recursive=y src/

# Lint SQL migration files with SQLFluff (dialect: sqlite)
sql-lint:
    uv run sqlfluff lint src/jobstack/sql

# Run pytest with code coverage tracking
test:
    uv run pytest --cov=src --cov-report=json --cov-report=term tests/

# Verify code meets CRAP complexity score threshold
crap-check:
    uv run python scripts/crap_gate.py

# Run all code quality checks in sequence
verify: lint fmt-check typecheck dead-code duplicate-check test crap-check sql-lint
    @echo "All quality checks passed successfully!"

# Setup local development environment and install Git pre-push hook
dev-setup:
    uv sync
    @mkdir -p .git/hooks
    @cp scripts/pre_push_hook.sh .git/hooks/pre-push
    @chmod +x .git/hooks/pre-push
    @echo "Git pre-push hook installed successfully!"

# One-time host provisioning: install podman, a persistent jobstack service
# (OpenRC on Alpine, systemd on Debian/Ubuntu) and Caddy so the WebUI is
# served at the DEPLOY_URL path. Auto-detects the distro and ends by running
# `just update` to pull and start the current image. Run this interactively;
# it may prompt for sudo/doas on the remote host.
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
# deploy/, ensure .env, log into GHCR, pull, restart the service, prune
# dangling images and verify the WebUI.
update TAG='latest':
    #!/bin/bash
    set -euo pipefail
    : "${DEPLOY_GHCR_PAT:?DEPLOY_GHCR_PAT is not set in deploy.cfg}"
    os="$(ssh {{ remote }} "sed -n 's/^ID=//p' /etc/os-release | tr -d '\"'")"
    esc="sudo"; svc="systemctl"
    if [ "$os" = "alpine" ]; then esc="doas"; svc="rc-service"; fi
    image_ref="{{ image }}:{{ TAG }}"
    ssh {{ remote }} "$esc -n mkdir -p {{ remote_src }}"
    COPYFILE_DISABLE=1 tar --no-xattrs -czf - --exclude='.DS_Store' deploy/ \
      | ssh {{ remote }} "$esc -n tar xzf - -C {{ remote_src }} \
          && $esc -n chown -R agent:agent {{ remote_src }}"
    ssh {{ remote }} "$esc -n cp -n {{ remote_src }}/deploy/env.example {{ remote_src }}/.env"
    ssh {{ remote }} "$esc -n chown agent:agent {{ remote_src }}/.env && $esc -n chmod 600 {{ remote_src }}/.env"
    printf '%s' "$DEPLOY_GHCR_PAT" | ssh {{ remote }} "$esc -n podman login ghcr.io -u {{ ghcr_user }} --password-stdin"
    ssh {{ remote }} "$esc -n podman pull \"$image_ref\""
    if [ "$os" = "alpine" ]; then
      ssh {{ remote }} "$esc -n cp {{ remote_src }}/deploy/openrc/jobstack.initd /etc/init.d/jobstack"
      ssh {{ remote }} "$esc -n chmod 0755 /etc/init.d/jobstack"
      ssh {{ remote }} "$esc -n cp {{ remote_src }}/deploy/openrc/jobstack.confd /etc/conf.d/jobstack"
      ssh {{ remote }} "$esc -n chmod 0644 /etc/conf.d/jobstack"
      printf 'JOBSTACK_IMAGE=%s\n' "$image_ref" | ssh {{ remote }} "$esc -n tee -a /etc/conf.d/jobstack"
    else
      ssh {{ remote }} "$esc -n cp {{ remote_src }}/deploy/systemd/jobstack.service /etc/systemd/system/jobstack.service"
      printf 'JOBSTACK_IMAGE=%s\n' "$image_ref" | ssh {{ remote }} "$esc -n tee /etc/jobstack.env"
      ssh {{ remote }} "$esc -n systemctl daemon-reload"
    fi
    ssh {{ remote }} "$esc -n $svc jobstack restart"
    ssh {{ remote }} "$esc -n podman image prune -f" || true
    for _ in $(seq 1 30); do
      if curl -sf -o /dev/null {{ deploy_url }}; then
        echo "WebUI is up"
        exit 0
      fi
      sleep 2
    done
    echo "TIMEOUT: WebUI never came up after restart" >&2
    exit 1

# Show service status on the deploy host
deploy-status:
    #!/bin/bash
    os="$(ssh {{ remote }} "sed -n 's/^ID=//p' /etc/os-release | tr -d '\"'")"
    esc="sudo"; svc="systemctl"
    if [ "$os" = "alpine" ]; then esc="doas"; svc="rc-service"; fi
    ssh {{ remote }} "$esc -n $svc jobstack status"

# Tail container logs on the deploy host
deploy-logs:
    #!/bin/bash
    os="$(ssh {{ remote }} "sed -n 's/^ID=//p' /etc/os-release | tr -d '\"'")"
    esc="sudo"
    if [ "$os" = "alpine" ]; then esc="doas"; fi
    ssh {{ remote }} "$esc -n podman logs --tail=50 {{ container }}"

# Open an interactive shell inside the running jobstack container
ssh:
    #!/bin/bash
    os="$(ssh {{ remote }} "sed -n 's/^ID=//p' /etc/os-release | tr -d '\"'")"
    esc="sudo"
    if [ "$os" = "alpine" ]; then esc="doas"; fi
    ssh -t {{ remote }} "$esc podman exec -it {{ container }} sh"
