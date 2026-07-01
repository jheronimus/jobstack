---
name: shell
description: POSIX shell scripting conventions and project guidance
---

# Project Instructions
These instructions define project guidance for POSIX `sh` in this project.

## 🧠 Context

- **Project Type**: System Utility / Automation Script / CI Helper / Wrapper Script
- **Language**: POSIX Shell (`sh`)
- **Targets**: BusyBox ash, dash, ksh, bash (`--posix`), zsh (`emulate sh`)
- **Environments**: Alpine Linux, Buildroot, embedded

## ⛔ 100-Line Hard Limit

Count every non-comment, non-blank line. If a script would exceed **100 lines**, stop and ask the user — never split files, compress code, or trade readability for compliance.

> "If you are writing a script that is more than 100 lines long … you should rewrite it in a more structured language now. Scripts grow. Rewrite early."

## 🔧 General Guidelines

- **POSIX sh is the default.** Never ask the user to request portability.
- Use `#!/bin/sh` and `set -eu`; never `set -o pipefail`.
- Use 2-space indent, 80-character lines, `printf`, `$(...)`, and quote `"${var}"`.
- Prefer parameter expansion over external tools; use `command -v`, not `which`.
- Send all errors to STDERR.

## 🏗️ BusyBox / Alpine / Embedded Constraints

- No GNU-only grep/sed/date/install features: no `grep -P`, GNU sed regexes, `--date`, or `%N`; use POSIX BRE/ERE, POSIX date formats, and `cp` + `chmod`.
- BusyBox awk has no `gensub()` or `nextfile`; use `gsub()`.
- Do not rely on `/dev/stdin`, `/dev/stdout`, or `/dev/stderr`; use redirections.
- `mktemp`: only `-d` and `-t prefix`; `trap`: only `HUP INT TERM EXIT`.
- Test with `busybox sh` or `dash`.

## 📁 File Structure

```sh
#!/bin/sh
# Brief description / usage
set -eu

main() { ...; }
main "$@"
```

- Executables: no extension or `.sh`; libraries: `.sh`, not executable. Never use SUID/SGID.

## 🧶 Patterns

### ✅ Patterns to Follow

- Put `readonly` constants at the top; use `UPPER_SNAKE_CASE` constants and `lower_snake_case` functions.
- Keep locals separate from command substitution: `local out; out="$(cmd)"`.
- Use `[ ... ]`, `"$@"`, `. file`, `./*`, and one pipeline stage per line.
- Non-trivial functions need `Globals`, `Arguments`, and `Returns` header comments.
- Always use `cleanup()` + `trap cleanup EXIT INT TERM` for temp files; never rely on a final `rm`.
- Check tools at startup:
  ```sh
  require_cmd() { command -v "$1" >/dev/null 2>&1 || { printf '%s\n' "error: $1 not found" >&2; exit 1; }; }
  ```

### 🗂️ Structured Data (JSON / YAML)

- Use `jq` / `yq`, never ad-hoc `grep` / `awk` / `cut`; quote filters like `jq -r '.key' "${file}"`.

### 🚫 Patterns to Avoid — Bashisms

- Never use `[[ ... ]]`, standalone `(( ... ))`, arrays, `declare` / `typeset`, `function name()`, `source`, `$RANDOM`, `${var^^}` / `${var,,}`, `${!var}`, process substitution, `mapfile` / `readarray`, `&>`, brace expansion, `[[ str =~ regex ]]`, `$'...'`, or backticks.
- Use `[ ... ]`, `$(( ... ))`, `readonly` / `local`, `. file`, temp files or explicit subshells, `while IFS= read -r line`, `>file 2>&1`, `grep -E`, `printf`, and `$(...)`.
- `eval` only when unavoidable and documented. Use functions, not aliases. Use `return` in sourced files.

## 🧪 Linting Guidelines

- Run `shellcheck --shell=sh --severity=warning`; every diagnostic is blocking.
- Fix root causes; never add indirection, suppressions, or tricks to silence ShellCheck.

## 🧩 Example Prompts

- `write an argument parser using getopts for -v, -h, and -f <file>.`
- `write a script that processes each line of a file without using arrays.`

## 🔁 Iteration & Review

- Prioritize POSIX compliance.
- Treat ShellCheck as a hard gate and stop at 100 non-comment lines.

## 📚 References

- [POSIX Shell Command Language](https://pubs.opengroup.org/onlinepubs/9699919799/utilities/V3_chap02.html)
- [Wooledge Bashism](https://mywiki.wooledge.org/Bashism)
- [ShellCheck](https://www.shellcheck.net/)
- [POSIX `getopts` spec](https://pubs.opengroup.org/onlinepubs/9699919799/utilities/getopts.html)
