set shell := ["bash", "-uc"]

# Show available commands
default:
    @just --list

# Compile sources to check for syntax errors
compile:
    uv run python -m compileall -q src scripts tests

# Lint Python code using Ruff
lint:
    uv run ruff check src scripts tests

# Check code formatting using Ruff
fmt-check:
    uv run ruff format --check src scripts tests

# Run static type checking using Mypy
typecheck:
    uv run mypy src scripts

# Scan for dead/unused code using Vulture
dead-code:
    uv run vulture

# Scan for duplicate code blocks using Pylint similarities detector
duplicate-check:
    uv run pylint --disable=all --enable=duplicate-code --recursive=y src/

# Check project dependencies using deptry
deptry-check:
    uv run deptry src scripts tests

# Run pytest with code coverage tracking
test:
    uv run pytest --cov=src --cov-report=json --cov-report=term tests/

# Verify code meets CRAP complexity score threshold
crap-check:
    uv run python scripts/crap_gate.py

# Run all code quality checks in sequence
verify: compile lint fmt-check typecheck dead-code duplicate-check deptry-check test crap-check
    @echo "All quality checks passed successfully!"

# Setup local development environment and install Git pre-push hook
setup:
    uv sync
    @mkdir -p .git/hooks
    @cp scripts/pre_push_hook.sh .git/hooks/pre-push
    @chmod +x .git/hooks/pre-push
    @echo "Git pre-push hook installed successfully!"
