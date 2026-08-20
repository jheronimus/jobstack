set shell := ["bash", "-uc"]

export PATH := "/opt/mise/installs/go/1.26.7/bin:" + env_var('PATH')
export GOROOT := "/opt/mise/installs/go/1.26.7"

DEPLOY_REMOTE := env_var_or_default("DEPLOY_REMOTE", "server.local")
DEPLOY_IMAGE := env_var_or_default("DEPLOY_IMAGE", "ghcr.io/jheronimus/jobstack:latest")
DEPLOY_CONTAINER := env_var_or_default("DEPLOY_CONTAINER", "jobstack")
DEPLOY_REMOTE_SRC := env_var_or_default("DEPLOY_REMOTE_SRC", "/home/user/.local/src/jobstack")

# Show available commands
default:
    @just --list

# Run tests
test:
    go test ./... -v

# Run linter
lint:
    golangci-lint run ./...

# Build binary
build:
    mkdir -p bin
    go build -v -o bin/jobstack ./cmd/jobstack

# Run all quality checks
validate:
    go test ./...
    golangci-lint run ./...
    @echo "All Go quality checks passed successfully!"

# Setup local git hooks
init:
    @git config core.hooksPath scripts/hooks
    @echo "Git pre-push hook configured successfully!"

# Pull rebuilt GitHub container image and restart on remote host (server.local)
update:
    ssh {{DEPLOY_REMOTE}} "docker pull {{DEPLOY_IMAGE}} && docker compose -f {{DEPLOY_REMOTE_SRC}}/deploy/docker-compose.yml up -d --remove-orphans"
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
