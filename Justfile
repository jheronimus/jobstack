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
setup:
    uv sync
    @mkdir -p .git/hooks
    @cp scripts/pre_push_hook.sh .git/hooks/pre-push
    @chmod +x .git/hooks/pre-push
    @echo "Git pre-push hook installed successfully!"

# Sync the checkout, rebuild the image, install OpenRC scripts, restart, verify
deploy:
    #!/bin/bash
    set -euo pipefail
    COPYFILE_DISABLE=1 tar --no-xattrs -czf - \
      --exclude='.git' --exclude='.venv' --exclude='*.db' \
      --exclude='__pycache__' --exclude='*.pyc' \
      --exclude='.mypy_cache' --exclude='.pytest_cache' --exclude='.ruff_cache' \
      --exclude='.agents' --exclude='.DS_Store' \
      --exclude='.coverage' --exclude='coverage.json' \
      --exclude='*.egg-info' --exclude='.env' --exclude='deploy.cfg' \
      . | ssh {{ remote }} "doas -n tar xzf - -C {{ remote_src }} \
        && doas -n chown -R agent:agent {{ remote_src }}"
    ssh {{ remote }} "doas -n podman build -t jobstack:latest {{ remote_src }}"
    ssh {{ remote }} "doas -n sh -c 'cp {{ remote_src }}/deploy/openrc/jobstack.initd /etc/init.d/jobstack && chmod 0755 /etc/init.d/jobstack && cp {{ remote_src }}/deploy/openrc/jobstack.confd /etc/conf.d/jobstack && chmod 0644 /etc/conf.d/jobstack'"
    ssh {{ remote }} "doas -n rc-service jobstack restart"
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
    ssh {{ remote }} "doas -n rc-service jobstack status"

# Tail container logs on the deploy host
deploy-logs:
    ssh {{ remote }} "doas -n podman logs --tail=50 {{ container }}"

# Open an interactive shell inside the running jobstack container
ssh:
    ssh -t {{ remote }} "doas -n podman exec -it {{ container }} sh"
