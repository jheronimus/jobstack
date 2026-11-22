#!/usr/bin/env bash
set -euo pipefail

TARGET_DIR="${JOBSTACK_DATA_DIR:-$HOME/.local/share/jobstack}/models"
mkdir -p "$TARGET_DIR"

echo "=== Ensuring Jobstack AI models in $TARGET_DIR ==="

# 1. System 1: Laya Multilingual Q8_0 GGUF (Decision Model)
LAYA_FILE="$TARGET_DIR/laya-multilingual-Q8_0.gguf"
if [ ! -f "$LAYA_FILE" ]; then
	echo "Downloading Laya Multilingual Q8_0 GGUF..."
	curl -fL -o "$LAYA_FILE" \
		"https://huggingface.co/Weidows/laya-multilingual-GGUF/resolve/main/laya-multilingual-Q8_0.gguf"
fi
(cd "$TARGET_DIR" && ln -sf "$(basename "$LAYA_FILE")" laya.gguf)

# 2. System 2: Qwen3.5 2B GGUF
QWEN_FILE="$TARGET_DIR/Qwen3.5-2B-Q4_K_M.gguf"
if [ ! -f "$QWEN_FILE" ]; then
	echo "Downloading Qwen3.5 2B GGUF..."
	curl -fsSL -o "$QWEN_FILE" \
		"https://huggingface.co/unsloth/Qwen3.5-2B-GGUF/resolve/main/Qwen3.5-2B-Q4_K_M.gguf"
fi

(cd "$TARGET_DIR" && ln -sf "$(basename "$QWEN_FILE")" qwen.gguf)

echo "=== All models ready in $TARGET_DIR ==="
