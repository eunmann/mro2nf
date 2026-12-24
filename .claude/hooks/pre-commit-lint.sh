#!/usr/bin/env bash
set -euo pipefail

# Pre-commit lint hook for Claude Code
# Runs golangci-lint --fix on the Go files a git commit takes, and blocks the
# commit (exit 2, with the reason on stderr) when issues remain.
# Auto-stages files that were auto-fixed by the linter.

# Read tool input from stdin
INPUT=$(cat)

# Only run for commands that run git commit, wherever it stands in them
COMMAND=$(jq -r '.tool_input.command // empty' <<< "$INPUT" 2>/dev/null || true)
ARG="(\"[^\"]*\"|'[^']*'|[^[:space:];&|]+)"
COMMIT="(^|[^[:alnum:]_.-])git([[:space:]]+(-[Cc][[:space:]]+$ARG|-[^[:space:];&|]+))*[[:space:]]+commit"
if ! [[ "$COMMAND" =~ $COMMIT ]]; then
    exit 0
fi
COMMIT_CMD="${BASH_REMATCH[0]}"
BEFORE="${COMMAND%%"$COMMIT_CMD"*}"

# Work at the root of the repository the commit is made in: the last cd before
# it, then its -C. A directory this can't resolve leaves the caller's.
CWD=$(jq -r '.cwd // empty' <<< "$INPUT" 2>/dev/null || true)
enter() {
    local dir="$1"
    dir="${dir#[\"\']}"
    dir="${dir%[\"\']}"
    cd -- "${dir/#\~/$HOME}" 2>/dev/null || true
}
[[ -z "$CWD" ]] || enter "$CWD"
if [[ "$BEFORE" =~ (.*[^[:alnum:]_.-]|^)cd[[:space:]]+$ARG ]]; then
    enter "${BASH_REMATCH[2]}"
fi
if [[ "$COMMIT_CMD" =~ [[:space:]]-C[[:space:]]+$ARG ]]; then
    enter "${BASH_REMATCH[1]}"
fi
cd "$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
# The shared lint cache keys entries by path: a linked worktree's run on it can
# apply stale fixes to another checkout's files.
if [[ -f .git ]]; then
    export GOLANGCI_LINT_CACHE="$PWD/.golangci-cache"
fi

# Get staged .go files (only in root module — exclude sub-modules like cdk/)
STAGED_FILES=$(git diff --cached --name-only --diff-filter=ACM -- '*.go' 2>/dev/null || true)
INDEXED_FILES="$STAGED_FILES"
# Files the working tree changes further: staging one whole would add changes
# the commit leaves out.
UNSTAGED_FILES=$(git diff --name-only -- '*.go' 2>/dev/null || true)

# The command stages files itself, after this hook: lint every changed file.
STAGES_ALL='git[^;&|]*[[:space:]]commit[^;&|]*[[:space:]](-[[:alpha:]]*a|--all([[:space:]]|$))'
if [[ "$BEFORE" =~ git[^\;\&\|]*[[:space:]](add|stage)[[:space:]] ]] || [[ "$COMMAND" =~ $STAGES_ALL ]]; then
    STAGED_FILES=$({
        git diff --name-only --diff-filter=ACM HEAD -- '*.go'
        git ls-files --others --exclude-standard -- '*.go'
    } 2>/dev/null | sort -u || true)
fi
if [[ -z "$STAGED_FILES" ]]; then
    exit 0
fi

# Filter out files in sub-modules (directories with their own go.mod)
ROOT_STAGED_FILES=""
while IFS= read -r file; do
    dir=$(dirname "$file")
    in_submodule=false
    while [[ "$dir" != "." ]]; do
        if [[ -f "$dir/go.mod" ]]; then
            in_submodule=true
            break
        fi
        dir=$(dirname "$dir")
    done
    if [[ "$in_submodule" == "false" ]]; then
        ROOT_STAGED_FILES="${ROOT_STAGED_FILES:+$ROOT_STAGED_FILES
}$file"
    fi
done <<< "$STAGED_FILES"

if [[ -z "$ROOT_STAGED_FILES" ]]; then
    exit 0
fi
STAGED_FILES="$ROOT_STAGED_FILES"

# Find unique package directories
PACKAGES=$(echo "$STAGED_FILES" | xargs -I{} dirname {} | sort -u | sed 's|$|/...|')

# Snapshot checksums before lint
declare -A CHECKSUMS
while IFS= read -r file; do
    if [[ -f "$file" ]]; then
        CHECKSUMS["$file"]=$(md5sum "$file" | awk '{print $1}')
    fi
done <<< "$STAGED_FILES"

# Run linter with auto-fix. --build-tags e2e keeps the tag-gated test/e2e
# harness in the lint set (the tag is additive; nothing else carries an e2e
# constraint), matching make lint / CI.
LINT_EXIT=0
LINT_OUT=$(mktemp)
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run --fix --build-tags e2e $PACKAGES >"$LINT_OUT" 2>&1 || LINT_EXIT=$?
cat "$LINT_OUT" >&2

# golangci exits 5 for "no go files to analyze" — e.g. every staged package is
# tag- or config-excluded. Nothing to lint is not a lint failure; without this
# a commit touching only such files would be spuriously blocked. `go run`
# launders the child's exit code to 1 and prints "exit status 5" instead, so
# match that line too.
# Defense in depth: only downgrade when golangci also reported zero findings
# (exit 5 and findings are mutually exclusive, but a bare string match alone
# could theoretically mask a failure whose output contains that line).
if { [[ $LINT_EXIT -eq 5 ]] || { [[ $LINT_EXIT -ne 0 ]] && grep -qx 'exit status 5' "$LINT_OUT"; }; } \
        && ! grep -qE '^[0-9]+ issues:' "$LINT_OUT"; then
    LINT_EXIT=0
fi
rm -f "$LINT_OUT"

# Re-stage the auto-fixed files that were staged whole. The command's own git
# add takes the fixes of the ones it stages.
RESTAGED=0
UNSTAGED_FIXES=""
while IFS= read -r file; do
    if [[ -f "$file" ]]; then
        NEW_CHECKSUM=$(md5sum "$file" | awk '{print $1}')
        if [[ "${CHECKSUMS[$file]:-}" != "$NEW_CHECKSUM" ]]; then
            if ! grep -qxF -- "$file" <<< "$INDEXED_FILES"; then
                continue
            elif grep -qxF -- "$file" <<< "$UNSTAGED_FILES"; then
                UNSTAGED_FIXES+=" $file"
            else
                git add "$file"
                RESTAGED=$((RESTAGED + 1))
            fi
        fi
    fi
done <<< "$STAGED_FILES"

if [[ $RESTAGED -gt 0 ]]; then
    echo "Auto-fixed and re-staged $RESTAGED file(s)"
fi

if [[ $LINT_EXIT -ne 0 ]]; then
    echo "Lint errors found. Fix them before committing." >&2
    exit 2
fi

if [[ -n "$UNSTAGED_FIXES" ]]; then
    echo "Auto-fixed files that also have unstaged changes:$UNSTAGED_FIXES. Stage the fixes, then commit again." >&2
    exit 2
fi

exit 0
