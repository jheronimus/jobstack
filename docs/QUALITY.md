# Code Quality Guidelines

We enforce a strict, automated quality gate both locally and in CI to maintain clean, readable, and simple code that is easy for humans and AI agents to understand.

---

## The Quality Gate Suite

The checks are unified under the `Justfile` and executed via a single command:
```bash
just verify
```

The suite runs the following **10 verification checks** in sequence:

| Phase | Tool | Purpose |
|---|---|---|
| **Compile** | `compileall` | Verifies all files have valid Python syntax. |
| **Lint** | `ruff check` | Enforces styling, layout, complexity (`C90`), and catches bugs. |
| **Format** | `ruff format` | Ensures consistent PEP 8 code formatting. |
| **Debug Print Check** | `ruff check --select T20` | Prevents raw print statements in production code. |
| **Type Check** | `mypy` | Performs type checking in lenient mode. |
| **Dead Code** | `vulture` | Scans for unused global functions, classes, and methods. |
| **Duplicate Code** | `pylint` | Prevents copy-pasting or duplicating helper functions. |
| **Dependencies** | `deptry` | Checks if imports match the declared dependencies. |
| **Unit Tests** | `pytest` | Runs the test suite with coverage tracking. |
| **CRAP Score** | `crap_gate.py` | Enforces a maximum CRAP score of 30. |

---

## The CRAP Score

We measure the **Change Risk Anti-Patterns (CRAP)** score of every function:
$$CRAP(m) = C(m)^2 \times (1 - Cov(m))^3 + C(m)$$
Where $C(m)$ is the Cyclomatic Complexity and $Cov(m)$ is the code coverage fraction (0.0 to 1.0).

*   **Threshold**: No function may exceed a CRAP score of **30.0**.
*   **Implication**: Simple functions (complexity $\le 5$) pass automatically without coverage. Complex functions must have unit tests to lower their CRAP score below 30.

---

## Local Git Hook (Pre-push)

To ensure validation checks are never forgotten, a Git pre-push hook runs the quality gate automatically on every push:
1.  Initialize the environment and install dependencies: `just setup`
2.  Any subsequent `git push` automatically runs the validation gate (`just verify`). If any check fails, the push is aborted.
3.  **Config Lock**: The hook automatically blocks the push if quality configuration files (`pyproject.toml`, `Justfile`, or scripts in `scripts/`) have been modified. This prevents AI agents from bypassing or relaxing the gates. To push changes to these configurations, the human must manually push using:
    ```bash
    git push --no-verify
    ```

---

## Continuous Integration (CI)

Our GitHub Actions workflow runs the exact same `just verify` check on every push or pull request targeting the `testing` and `main` branches. Merges to `main` require a passing CI check.
