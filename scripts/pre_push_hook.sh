#!/bin/bash
# Pre-push hook to enforce quality gates and config locking

# Read stdin to get range of commits being pushed
read -r local_ref local_sha remote_ref remote_sha

# Handle new branch or untracked branch cases
if [ "$remote_sha" = "0000000000000000000000000000000000000000" ] || [ -z "$remote_sha" ]; then
    if git rev-parse --verify origin/testing >/dev/null 2>&1; then
        range="origin/testing..$local_sha"
    elif git rev-parse --verify origin/main >/dev/null 2>&1; then
        range="origin/main..$local_sha"
    else
        # Fallback to checking only the last commit if no remote branch exists
        range="HEAD~1..HEAD"
    fi
else
    range="$remote_sha..$local_sha"
fi

# Lock config files from being pushed by automated agents
if [ -n "$range" ]; then
    if git diff --name-only "$range" 2>/dev/null | grep -qE "(pyproject.toml|Justfile|scripts/crap_gate.py|scripts/pre_push_hook.sh|\.github/)"; then
        echo "⚠️ Quality gate configuration modified! Push blocked."
        echo "Human review required. Please push manually using 'git push --no-verify'."
        exit 1
    fi
fi

echo "Running pre-push quality checks..."
just verify
