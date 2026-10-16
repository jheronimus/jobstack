#!/bin/sh
set -e

# Start llama-server if binary exists
if command -v llama-server >/dev/null 2>&1; then
	models_dir="${JOBSTACK_DATA_DIR:-/var/lib/jobstack}/models"
	mkdir -p "$models_dir"
	echo "Starting llama-server (models: $models_dir) on port 8081..."
	llama-server \
		--models-dir "$models_dir" \
		--host 127.0.0.1 \
		--port 8081 \
		--ctx-size 4096 \
		--n-predict 2048 \
		--parallel 1 \
		--reasoning off \
		&
fi

exec /app/jobstack "$@"
