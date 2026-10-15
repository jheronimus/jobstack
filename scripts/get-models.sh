#!/usr/bin/env bash
set -euo pipefail

TARGET_DIR="${JOBSTACK_DATA_DIR:-$HOME/.local/share/jobstack}/models"
mkdir -p "$TARGET_DIR"

echo "=== Ensuring Jobstack AI models in $TARGET_DIR ==="

# 1. System 1: Laya Multilingual
LAYA_DIR="$TARGET_DIR/laya-multilingual"
mkdir -p "$LAYA_DIR"

if [ ! -f "$LAYA_DIR/tokenizer.json" ]; then
	echo "Downloading Laya tokenizer..."
	curl -fsSL -o "$LAYA_DIR/tokenizer.json" \
		"https://huggingface.co/Emerald7664/laya-multilingual-onnx/resolve/main/tokenizer.json"
fi

if [ ! -f "$LAYA_DIR/model.onnx" ]; then
	echo "Downloading Laya model.onnx..."
	curl -fsSL -o "$LAYA_DIR/model.onnx" \
		"https://huggingface.co/Emerald7664/laya-multilingual-onnx/resolve/main/model.onnx"
fi

# 2. System 2: Qwen3.5 0.8B GGUF
QWEN_FILE="$TARGET_DIR/qwen3.5-0.8b-instruct-q4_k_m.gguf"
if [ ! -f "$QWEN_FILE" ]; then
	echo "Downloading Qwen3.5 0.8B GGUF..."
	curl -fsSL -o "$QWEN_FILE" \
		"https://huggingface.co/unsloth/Qwen3.5-0.8B-GGUF/resolve/main/Qwen3.5-0.8B-Q4_K_M.gguf"
fi

(cd "$TARGET_DIR" && ln -sf "$(basename "$QWEN_FILE")" qwen.gguf)

echo "=== All models ready in $TARGET_DIR ==="
