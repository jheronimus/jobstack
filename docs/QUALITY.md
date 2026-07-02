# Code Quality Guidelines

The quality gate is intentionally small and high-signal. Run it locally and in
CI with:

```sh
just verify
```

## Checks

| Tool | Purpose |
|---|---|
| Ruff check | Detect errors, risky patterns, import issues, and excess complexity |
| Ruff format | Enforce consistent formatting |
| Mypy | Type-check application and test code |
| Vulture | Scan for dead/unused code |
| Pylint | Scan for duplicate code blocks |
| Pytest + coverage | Verify behavior with branch coverage |
| CRAP score | Detect complex, untested code (threshold 30.0) |

Project coverage must remain at or above 80%. Coverage is a backstop, not a
substitute for tests that assert meaningful behavior.

Compileall is redundant with parsing by Ruff, Mypy, and Pytest. Dependency scanning gates are omitted until the codebase provides evidence that they would catch useful problems.

## Local hook

`just setup` installs `scripts/pre_push_hook.sh` into `.git/hooks/pre-push`.
Every push runs `just verify`. The hook does not lock configuration files;
review and CI protect changes to the gate.

## Continuous integration

GitHub Actions runs `just verify` for every push to `main`. Actions are pinned
to immutable commit SHAs. All active work happens directly on `main` until the
project needs a branch-based review workflow.
