---
name: make
description: Portable Makefile conventions and project guidance
---

# Project Instructions
These instructions define project guidance for portable Makefiles in this project.

## 🧠 Context

- **Project Type**: CLI Tool / System Utility / Native Build
- **Language**: Makefile
- **Targets**: GNU make on Linux or macOS, BSD make on *BSD
- **Environments**: Unix-like systems with POSIX userland tools

## 🔧 General Guidelines

- **Portability is the default.** Never ask the user to request portable make behavior.
- Target the GNU make / BSD make overlap; require explicit opt-in for non-portable features.
- Use literal tabs in recipe lines. Keep the first target sensible and non-destructive: never install files, modify system state, or fetch from the network by default.
- Respect `PREFIX`, `DESTDIR`, `BINDIR`, `LIBDIR`, `DATADIR`, and `MANDIR`; never hardcode install paths.
- Use `$(CC)`, `$(CFLAGS)`, `$(CPPFLAGS)`, `$(LDFLAGS)`, and `$(LDLIBS)` instead of hardcoded compiler commands or flags.
- Honor user overrides for paths, compilers, and flags.
- Assume only default Unix tools: `sh`, `mkdir`, `cp`, `mv`, `rm`, `ln`, `chmod`, `sed`, `awk`. Avoid `python`, `rsync`, `pkg-config`, `realpath`, `readlink -f`, GNU `sed -i`, `install -D`, and non-portable `stat` flags.

## 📁 File Structure

```make
PREFIX = /usr/local
DESTDIR =
BINDIR = $(PREFIX)/bin
CC = cc
CFLAGS =
CPPFLAGS =
LDFLAGS =
LDLIBS =

.PHONY: all install uninstall clean distclean

all: prog
prog: prog.o
	$(CC) $(LDFLAGS) -o $@ prog.o $(LDLIBS)
install: prog
uninstall:
clean:
```

## 🧶 Patterns

### ✅ Patterns to Follow

- Use `.PHONY` for non-file targets.
- Prefer explicit dependencies and single-output rules.
- Use portable automatic variables like `$@` and `$<`.
- Keep `install`, `uninstall`, `clean`, and `distclean` idempotent.
- `install` should create only expected artifacts; `uninstall` should remove exactly those artifacts and nothing else.
- Stage installs through `DESTDIR` for validation instead of writing into live system paths.
- Keep recipes shell-portable: quote paths safely and avoid shell-specific features.
- Ensure correct rebuilds and parallel safety; rules must not trample shared files.

### 🚫 Patterns to Avoid

- Don’t use GNU-only or BSD-only features unless the user explicitly asks: GNU `%` rules, order-only prerequisites, `$^`, `$(eval)`, `.ONESHELL`; BSD `.for`, `.include`, `.PATH`, `.ORDER`.
- Don’t hardcode `/usr/local`, `gcc`, `clang`, or unoverrideable flags.
- Don’t hide core build, install, or uninstall logic in opaque helper scripts.
- Don’t make `clean` or `uninstall` remove source files, user data, or unrelated system paths.
- Don’t download dependencies or perform network access in default build targets.

## 🧪 Testing Guidelines

- Validate with `make -n`; also run `gmake -n` and `bmake -n` where available.
- Test `install` and `uninstall` against a temporary `DESTDIR`.
- Treat dry-run, portability, install, and uninstall failures as blocking.

## 🧩 Example Prompts

- `write a portable Makefile that builds a small C program and installs it under PREFIX.`
- `add clean, distclean, install, and uninstall targets that work on macOS, Linux, and BSD.`
- `rewrite this Makefile to avoid GNU-only features and use portable install paths.`

## 🔁 Iteration & Review

- Prioritize portability across macOS, Linux, and *BSD.
- Fix root causes; never hide portability problems in helper scripts, shell one-liners, or tool-specific branches.
- Keep build, install, and uninstall behavior explicit, reversible, and easy to audit.

## 📚 References

- [POSIX `make`](https://pubs.opengroup.org/onlinepubs/9699919799/utilities/make.html)
- [GNU Coding Standards: Directory Variables](https://www.gnu.org/prep/standards/html_node/Directory-Variables.html)
- [NetBSD `make(1)`](https://man.netbsd.org/make.1)
