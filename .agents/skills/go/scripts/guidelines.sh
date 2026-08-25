#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
JSON_PATH="${SCRIPT_DIR}/../guidelines.json"

if [[ ! -f "$JSON_PATH" ]]; then
  echo "Error: guidelines.json not found at $JSON_PATH" >&2
  exit 1
fi

normalize_version() {
  local v="$1"
  v="${v#go}"
  if [[ "$v" =~ ^([0-9]+)\.([0-9]+) ]]; then
    echo "${BASH_REMATCH[1]}.${BASH_REMATCH[2]}"
  else
    echo "$v"
  fi
}

version_to_num() {
  local v="$1"
  v="${v#go}"
  if [[ "$v" =~ ^([0-9]+)\.([0-9]+) ]]; then
    local major="${BASH_REMATCH[1]}"
    local minor="${BASH_REMATCH[2]}"
    echo $(( major * 1000 + minor ))
  else
    echo 999999
  fi
}

detect_version_from_file() {
  local file="$1"
  local dir
  if [[ -d "$file" ]]; then
    dir="$file"
  else
    dir="$(dirname "$file")"
  fi

  local current="$dir"
  while [[ "$current" != "/" && -n "$current" ]]; do
    if [[ -f "$current/go.mod" ]]; then
      local gv
      gv=$(awk '/^go [0-9]+\.[0-9]+/ { print $2; exit }' "$current/go.mod")
      if [[ -n "$gv" ]]; then
        normalize_version "$gv"
        return
      fi
    fi
    current="$(dirname "$current")"
  done

  if command -v go >/dev/null 2>&1; then
    local toolchain_ver
    toolchain_ver=$(go env GOVERSION 2>/dev/null || true)
    if [[ -n "$toolchain_ver" ]]; then
      normalize_version "$toolchain_ver"
      return
    fi
  fi

  echo "1.27"
}

cmd_list() {
  local target_ver=""
  local file_path=""

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --go-version)
        target_ver="$2"
        shift 2
        ;;
      --file-path)
        file_path="$2"
        shift 2
        ;;
      -h|--help)
        echo "Usage: $0 list [--go-version <version> | --file-path <path> | <path>]"
        return 0
        ;;
      *)
        if [[ -z "$file_path" ]]; then
          file_path="$1"
          shift
        else
          echo "Error: unrecognized argument: $1" >&2
          return 1
        fi
        ;;
    esac
  done

  if [[ -z "$target_ver" ]]; then
    if [[ -n "$file_path" ]]; then
      target_ver=$(detect_version_from_file "$file_path")
    else
      target_ver="1.27"
    fi
  else
    target_ver=$(normalize_version "$target_ver")
  fi

  local target_num
  target_num=$(version_to_num "$target_ver")

  jq -r --argjson target_num "$target_num" '
    def v_num(v):
      (v | split(".") | (.[0]|tonumber)*1000 + (.[1]|tonumber));
    .[] | select(v_num(.since_version) <= $target_num) | "\(.id): \(.guideline)"
  ' "$JSON_PATH"
}

cmd_explain() {
  if [[ $# -eq 0 ]]; then
    echo "Usage: $0 explain <guideline_id...>" >&2
    return 1
  fi

  local ids=("$@")
  local json_ids
  json_ids=$(printf '%s\n' "${ids[@]}" | jq -R . | jq -s .)

  jq -r --argjson ids "$json_ids" '
    .[] | select(.id as $curr | $ids | index($curr)) |
    "\(.id):\n  Since: Go \(.since_version)\n\n  Summary:\n    \(.guideline)\n\n  Details:\n    \(.details)" +
    (if (.examples | length) > 0 then
      "\n\n  Examples:" +
      (range(0; .examples | length) as $i |
        (if (.examples | length) > 1 then "\n\n  Example \($i + 1):" else "" end) +
        "\n\n  Before:\n    " + (.examples[$i].before | join("\n    ")) +
        "\n\n  After:\n    " + (.examples[$i].after | join("\n    "))
      )
    else "" end) + "\n\n------------------------------------------------------------\n"
  ' "$JSON_PATH"
}

case "${1:-}" in
  list)
    shift
    cmd_list "$@"
    ;;
  explain)
    shift
    cmd_explain "$@"
    ;;
  -h|--help|help)
    echo "Modern Go Guidelines Helper"
    echo "Usage:"
    echo "  $0 list [--go-version <ver> | --file-path <path>]"
    echo "  $0 explain <guideline_id...>"
    ;;
  *)
    if [[ $# -gt 0 ]]; then
      cmd_explain "$@"
    else
      echo "Usage: $0 {list|explain} [args...]"
      exit 1
    fi
    ;;
esac
