set shell := ["bash", "-uc"]

# Show available commands
default:
    @just --list

# Lint Python code using Ruff
lint:
    uv run ruff check src scripts tests

# Check code formatting using Ruff
fmt-check:
    uv run ruff format --check src scripts tests

# Run static type checking using Mypy
typecheck:
    uv run mypy src tests

# Scan for dead/unused code using Vulture
dead-code:
    uv run vulture

# Scan for duplicate code blocks using Pylint similarities detector
duplicate-check:
    uv run pylint --disable=all --enable=duplicate-code --recursive=y src/

# Lint SQL migration files with SQLFluff (dialect: sqlite)
sql-lint:
    uv run sqlfluff lint src/jobstack/sql

# Run pytest with code coverage tracking
test:
    uv run pytest --cov=src --cov-report=json --cov-report=term tests/

# Verify code meets CRAP complexity score threshold
crap-check:
    uv run python scripts/crap_gate.py

# Run all code quality checks in sequence
verify: lint fmt-check typecheck dead-code duplicate-check test crap-check sql-lint
    @echo "All quality checks passed successfully!"

# Setup local development environment and install Git pre-push hook
setup:
    uv sync
    @mkdir -p .git/hooks
    @cp scripts/pre_push_hook.sh .git/hooks/pre-push
    @chmod +x .git/hooks/pre-push
    @echo "Git pre-push hook installed successfully!"
