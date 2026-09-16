set shell := ["bash", "-uc"]

REMOTE := "devbox"
APP_DIR := "/projects/jobstack"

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

# Deploy code to devbox: pull, build binary, restart daemon
deploy:
    ssh {{REMOTE}} "cd {{APP_DIR}} && git pull && just build && ./scripts/service.sh restart"
    @echo "Jobstack deployed and running in devbox!"

# Start daemon in devbox
start:
    ssh {{REMOTE}} "cd {{APP_DIR}} && ./scripts/service.sh start"

# Stop daemon in devbox
stop:
    ssh {{REMOTE}} "cd {{APP_DIR}} && ./scripts/service.sh stop"

# Restart daemon in devbox
restart:
    ssh {{REMOTE}} "cd {{APP_DIR}} && ./scripts/service.sh restart"

# View daemon logs in devbox
logs lines="100":
    ssh -t {{REMOTE}} "cd {{APP_DIR}} && ./scripts/service.sh logs {{lines}}"

# Check daemon status and database stats
status:
    ssh {{REMOTE}} "cd {{APP_DIR}} && ./scripts/service.sh status"

# Open interactive shell in devbox inside project directory
shell:
    ssh -t {{REMOTE}} "cd {{APP_DIR}} && zsh"
