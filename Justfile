set shell := ["bash", "-uc"]
set dotenv-load := true
set dotenv-filename := "deploy.cfg"

DEPLOY_REMOTE   := env_var_or_default("DEPLOY_REMOTE",   "server.local")
DEPLOY_DEVBOX   := env_var_or_default("DEPLOY_DEVBOX",   "projects")
DEPLOY_APP_DIR  := env_var_or_default("DEPLOY_APP_DIR",  "/projects/jobstack")
DEPLOY_LOG_FILE := env_var_or_default("DEPLOY_LOG_FILE", "/home/user/.local/share/jobstack/jobstack.log")

BIN_DIR         := justfile_directory() + "/bin"
BIN_PATH        := BIN_DIR + "/jobstack"
REPO_DIR        := justfile_directory()
PLIST_LABEL     := "com.jobstack.daemon"
PLIST_PATH      := env_var("HOME") + "/Library/LaunchAgents/" + PLIST_LABEL + ".plist"
LOCAL_DATA_DIR  := env_var("HOME") + "/.local/share/jobstack"
LOCAL_CONF_DIR  := env_var("HOME") + "/.config/jobstack"
LOCAL_LOG_FILE  := LOCAL_DATA_DIR + "/jobstack.log"
JOBSTACK_PORT   := env_var_or_default("JOBSTACK_PORT", "8000")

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

# Run daemon locally in foreground
run: build
    ./bin/jobstack

# Install daemon to launchd and start it
install: build
    @mkdir -p "$HOME/Library/LaunchAgents" "{{LOCAL_DATA_DIR}}" "{{LOCAL_CONF_DIR}}"
    @sed \
        -e "s|__BINARY__|{{BIN_PATH}}|g" \
        -e "s|__WORKDIR__|{{REPO_DIR}}|g" \
        -e "s|__LOGFILE__|{{LOCAL_LOG_FILE}}|g" \
        -e "s|__PATH__|/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin|g" \
        -e "s|__PORT__|{{JOBSTACK_PORT}}|g" \
        deploy/com.jobstack.daemon.plist.template > "{{PLIST_PATH}}"
    @launchctl unload "{{PLIST_PATH}}" 2>/dev/null || true
    @launchctl load -w "{{PLIST_PATH}}"
    @echo "Jobstack daemon installed and launched via launchd on port {{JOBSTACK_PORT}}!"

# Uninstall daemon from launchd
uninstall:
    @launchctl unload "{{PLIST_PATH}}" 2>/dev/null || true
    @rm -f "{{PLIST_PATH}}"
    @echo "Jobstack daemon uninstalled from launchd."

# Start local daemon
start:
    @launchctl load -w "{{PLIST_PATH}}"
    @echo "Jobstack started!"

# Stop local daemon
stop:
    @launchctl unload "{{PLIST_PATH}}" 2>/dev/null || true
    @echo "Jobstack stopped!"

# Rebuild and restart local daemon
restart: build
    @launchctl unload "{{PLIST_PATH}}" 2>/dev/null || true
    @launchctl load -w "{{PLIST_PATH}}"
    @echo "Jobstack restarted!"

# View live logs of local running daemon
logs lines="100":
    tail -f -n {{lines}} "{{LOCAL_LOG_FILE}}"

# Check local daemon status, DB stats, and WebUI health
status:
    @echo "=== launchd status ==="
    @launchctl list | grep {{PLIST_LABEL}} || echo "Daemon not loaded in launchd"
    @echo "=== Process status ==="
    @pgrep -a jobstack | grep -v defunct || echo "No running jobstack process"
    @echo "=== Database & Service stats ==="
    @./bin/jobstack -status 2>/dev/null || echo "Cannot read local DB status"
    @echo "=== WebUI HTTP health (http://localhost:{{JOBSTACK_PORT}}/) ==="
    @curl -s -m 2 http://localhost:{{JOBSTACK_PORT}}/status && echo "" || echo "WebUI not responding on :{{JOBSTACK_PORT}}"

# Migrate DB and sessions from server devbox container
migrate-from-server:
    @mkdir -p "{{LOCAL_DATA_DIR}}" "{{LOCAL_CONF_DIR}}"
    @echo "Backing up existing local data if present..."
    @if [ -f "{{LOCAL_DATA_DIR}}/jobstack.db" ]; then cp "{{LOCAL_DATA_DIR}}/jobstack.db" "{{LOCAL_DATA_DIR}}/jobstack.db.bak"; fi
    @echo "Fetching DB and state from {{DEPLOY_REMOTE}}..."
    ssh {{DEPLOY_REMOTE}} "docker exec {{DEPLOY_DEVBOX}} tar -cz --exclude='*.log' --exclude='*.pid' -C /home/user/.local/share jobstack" | tar -xz -C "$HOME/.local/share"
    @echo "Fetching telegram session from {{DEPLOY_REMOTE}}..."
    ssh {{DEPLOY_REMOTE}} "docker exec {{DEPLOY_DEVBOX}} tar -cz -C /home/user/.config jobstack" | tar -xz -C "$HOME/.config"
    @echo "Migration complete!"

# --- Remote management (server.local devbox) ---

# Pull latest main, rebuild, and hot-restart inside devbox on server.local
remote-update:
    ssh {{DEPLOY_REMOTE}} "docker exec {{DEPLOY_DEVBOX}} bash -c 'set -e; cd {{DEPLOY_APP_DIR}} && git pull && just build && pkill -x jobstack; nohup ./bin/jobstack >>{{DEPLOY_LOG_FILE}} 2>&1 </dev/null &'"
    @echo "Jobstack updated and restarted in devbox on {{DEPLOY_REMOTE}}!"

# Open interactive shell inside devbox in the project directory
remote-shell:
    ssh -t {{DEPLOY_REMOTE}} "docker exec -it {{DEPLOY_DEVBOX}} bash -c 'cd {{DEPLOY_APP_DIR}} && exec bash'"

# View live logs of the running daemon on server.local
remote-logs lines="100":
    ssh -t {{DEPLOY_REMOTE}} "docker exec {{DEPLOY_DEVBOX}} tail -f -n {{lines}} {{DEPLOY_LOG_FILE}}"

# Check daemon status and service health on server.local
remote-status:
    ssh {{DEPLOY_REMOTE}} "docker ps -f name={{DEPLOY_DEVBOX}} && docker exec {{DEPLOY_DEVBOX}} bash -c 'pgrep -a jobstack | grep -v defunct || echo \"WARN: no jobstack process\"' && curl -s http://localhost:8000/status && echo ''"
