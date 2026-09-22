set shell := ["bash", "-uc"]
set dotenv-load := true
set dotenv-filename := "deploy.cfg"

DEPLOY_REMOTE   := env_var_or_default("DEPLOY_REMOTE",   "server.local")
DEPLOY_DEVBOX   := env_var_or_default("DEPLOY_DEVBOX",   "projects")
DEPLOY_APP_DIR  := env_var_or_default("DEPLOY_APP_DIR",  "/projects/jobstack")
DEPLOY_LOG_FILE := env_var_or_default("DEPLOY_LOG_FILE", "/home/user/.local/share/jobstack/jobstack.log")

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

# Pull latest main, rebuild, and hot-restart inside devbox on server.local
update:
    ssh {{DEPLOY_REMOTE}} "docker exec {{DEPLOY_DEVBOX}} bash -c 'set -e; cd {{DEPLOY_APP_DIR}} && git pull && just build && pkill -x jobstack; nohup ./bin/jobstack >>{{DEPLOY_LOG_FILE}} 2>&1 </dev/null &'"
    @echo "Jobstack updated and restarted in devbox on {{DEPLOY_REMOTE}}!"

# Open interactive shell inside devbox in the project directory
shell:
    ssh -t {{DEPLOY_REMOTE}} "docker exec -it {{DEPLOY_DEVBOX}} bash -c 'cd {{DEPLOY_APP_DIR}} && exec bash'"

# View live logs of the running daemon
logs lines="100":
    ssh -t {{DEPLOY_REMOTE}} "docker exec {{DEPLOY_DEVBOX}} tail -f -n {{lines}} {{DEPLOY_LOG_FILE}}"

# Check daemon status and service health
status:
    ssh {{DEPLOY_REMOTE}} "docker ps -f name={{DEPLOY_DEVBOX}} && docker exec {{DEPLOY_DEVBOX}} bash -c 'pgrep -a jobstack | grep -v defunct || echo \"WARN: no jobstack process\"' && curl -s http://localhost:8000/status && echo ''"
