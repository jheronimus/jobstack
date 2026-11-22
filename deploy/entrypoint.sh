#!/bin/sh
set -e

# Start llama-server if binary exists
if command -v llama-server >/dev/null 2>&1; then
	models_dir="${JOBSTACK_DATA_DIR:-/var/lib/jobstack}/models"
	mkdir -p "$models_dir"
	echo "Starting llama-server (models: $models_dir) on port 8081..."
	export LLAMA_ARG_CACHE_RAM=0
	export LLAMA_ARG_REPEAT_PENALTY=1.1
	export LLAMA_ARG_FREQUENCY_PENALTY=0.3
	export LLAMA_ARG_PRESENCE_PENALTY=0.3
	export LLAMA_ARG_THREADS=2
	export LLAMA_ARG_SLEEP_IDLE_SECONDS=300
	llama-server \
		--models-dir "$models_dir" \
		--host 127.0.0.1 \
		--port 8081 \
		--threads 2 \
		--ctx-size 32768 \
		--n-predict 4096 \
		--parallel 1 \
		--cache-ram 0 \
		--repeat-penalty 1.1 \
		--frequency-penalty 0.3 \
		--presence-penalty 0.3 \
		--reasoning off \
		--sleep-idle-seconds 300 \
		&
fi

exec /app/jobstack "$@"
