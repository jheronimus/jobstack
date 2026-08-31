set shell := ["bash", "-uc"]
set dotenv-load := true
set dotenv-filename := "deploy.cfg"

DEPLOY_REMOTE := env_var_or_default("DEPLOY_REMOTE", "server.local")
DEPLOY_IMAGE := env_var_or_default("DEPLOY_IMAGE", "ghcr.io/jheronimus/jobstack:latest")
DEPLOY_CONTAINER := env_var_or_default("DEPLOY_CONTAINER", "jobstack")
DEPLOY_REMOTE_SRC := env_var_or_default("DEPLOY_REMOTE_SRC", "/home/user/.local/src/jobstack")
DEPLOY_GHCR_PAT := env_var_or_default("DEPLOY_GHCR_PAT", "")
DEPLOY_GHCR_USER := env_var_or_default("DEPLOY_GHCR_USER", "jheronimus")

# Show available commands
default:
    @just --list

# Run tests
test:
    go test -v ./...

# Run linter
lint:
    go vet ./...

# Build binary
build:
    mkdir -p bin
    go build -v -o bin/jobstack ./cmd/jobstack

# Run all quality checks
validate:
    go test ./...
    go vet ./...
    @echo "All Go quality checks passed successfully!"

# Setup local git hooks
init:
    @git config core.hooksPath scripts/hooks
    @echo "Git pre-push hook configured successfully!"

# Pull rebuilt GitHub container image and restart on remote host (server.local)
update:
    ssh {{DEPLOY_REMOTE}} "if [ -n '{{DEPLOY_GHCR_PAT}}' ]; then echo '{{DEPLOY_GHCR_PAT}}' | docker login ghcr.io -u {{DEPLOY_GHCR_USER}} --password-stdin; fi && docker pull {{DEPLOY_IMAGE}} && docker compose -f {{DEPLOY_REMOTE_SRC}}/deploy/docker-compose.yml up -d --remove-orphans"
    @echo "Container updated and running on {{DEPLOY_REMOTE}}!"

# Open interactive shell in running remote container
shell:
    ssh -t {{DEPLOY_REMOTE}} "docker exec -it {{DEPLOY_CONTAINER}} sh"

# View live logs of running remote container
logs:
    ssh -t {{DEPLOY_REMOTE}} "docker logs -f --tail 100 {{DEPLOY_CONTAINER}}"

# Check remote container status and database stats
status:
    ssh {{DEPLOY_REMOTE}} "docker ps -f name={{DEPLOY_CONTAINER}} && curl -s http://localhost:8000/status && echo ''"
