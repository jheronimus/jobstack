#!/usr/bin/env bash
set -euo pipefail

APP_DIR="/projects/jobstack"
BIN="${APP_DIR}/bin/jobstack"
DATA_DIR="${JOBSTACK_DATA_DIR:-/home/user/.local/share/jobstack}"
CONFIG_DIR="${JOBSTACK_CONFIG_DIR:-/home/user/.config/jobstack}"
PID_FILE="${DATA_DIR}/jobstack.pid"
LOG_FILE="${DATA_DIR}/jobstack.log"
PORT="${JOBSTACK_PORT:-8000}"
HOST="${JOBSTACK_HOST:-0.0.0.0}"

mkdir -p "${DATA_DIR}" "${CONFIG_DIR}"

is_running() {
    if [[ -f "${PID_FILE}" ]]; then
        local pid
        pid=$(cat "${PID_FILE}" 2>/dev/null || true)
        if [[ -n "${pid}" ]] && kill -0 "${pid}" 2>/dev/null; then
            return 0
        fi
    fi
    return 1
}

start() {
    if is_running; then
        local pid
        pid=$(cat "${PID_FILE}")
        echo "jobstack is already running (PID: ${pid})"
        return 0
    fi

    if [[ ! -x "${BIN}" ]]; then
        echo "Binary not found at ${BIN}, building..."
        (cd "${APP_DIR}" && just build)
    fi

    echo "Starting jobstack daemon..."

    # Source secrets if available
    if [[ -f /home/user/secrets/.env ]]; then
        set -a
        # shellcheck disable=SC1091
        source /home/user/secrets/.env
        set +a
    fi

    export JOBSTACK_DATA_DIR="${DATA_DIR}"
    export JOBSTACK_CONFIG_DIR="${CONFIG_DIR}"
    export JOBSTACK_PORT="${PORT}"
    export JOBSTACK_HOST="${HOST}"
    export TZ="Etc/GMT-3"

    setsid "${BIN}" < /dev/null >> "${LOG_FILE}" 2>&1 &
    local new_pid=$!
    echo "${new_pid}" > "${PID_FILE}"

    sleep 1
    if kill -0 "${new_pid}" 2>/dev/null; then
        echo "jobstack started successfully (PID: ${new_pid})"
        echo "Logs: ${LOG_FILE}"
    else
        echo "Failed to start jobstack. Recent logs:"
        tail -n 20 "${LOG_FILE}"
        rm -f "${PID_FILE}"
        exit 1
    fi
}

stop() {
    if ! is_running; then
        echo "jobstack is not running"
        rm -f "${PID_FILE}"
        return 0
    fi

    local pid
    pid=$(cat "${PID_FILE}")
    echo "Stopping jobstack (PID: ${pid})..."
    kill -TERM "${pid}" 2>/dev/null || true

    for _ in {1..20}; do
        if ! kill -0 "${pid}" 2>/dev/null; then
            echo "jobstack stopped"
            rm -f "${PID_FILE}"
            return 0
        fi
        sleep 0.5
    done

    echo "jobstack did not stop gracefully, sending SIGKILL..."
    kill -KILL "${pid}" 2>/dev/null || true
    rm -f "${PID_FILE}"
    echo "jobstack killed"
}

restart() {
    stop
    sleep 1
    start
}

status() {
    if is_running; then
        local pid
        pid=$(cat "${PID_FILE}")
        echo "jobstack is running (PID: ${pid})"
        if command -v curl >/dev/null 2>&1; then
            echo "Status endpoint response:"
            curl -s "http://127.0.0.1:${PORT}/status" || true
            echo ""
        fi
    else
        echo "jobstack is NOT running"
        exit 1
    fi
}

logs() {
    if [[ ! -f "${LOG_FILE}" ]]; then
        echo "Log file ${LOG_FILE} does not exist yet"
        exit 1
    fi
    tail -f -n "${1:-100}" "${LOG_FILE}"
}

case "${1:-status}" in
    start)
        start
        ;;
    stop)
        stop
        ;;
    restart)
        restart
        ;;
    status)
        status
        ;;
    logs)
        logs "${2:-100}"
        ;;
    *)
        echo "Usage: $0 {start|stop|restart|status|logs}"
        exit 1
        ;;
esac
