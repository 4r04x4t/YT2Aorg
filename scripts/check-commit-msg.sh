#!/bin/sh
# Verifies that a commit message follows Conventional Commits 1.0.0.
# Usage: check-commit-msg.sh <path to commit message file>
set -eu

subject=$(sed -n '1p' "${1:?usage: check-commit-msg.sh <commit message file>}")

case "$subject" in
"Merge "* | "Revert "*) exit 0 ;;
esac

pattern='^(feat|fix|docs|style|refactor|perf|test|build|ci|chore|revert)(\([a-z0-9._/-]+\))?!?: .+'
if ! printf '%s\n' "$subject" | grep -Eq "$pattern"; then
	echo "commit message does not follow Conventional Commits:" >&2
	echo "  $subject" >&2
	echo "expected: <type>(<optional scope>): <description>" >&2
	echo "types: feat fix docs style refactor perf test build ci chore revert" >&2
	exit 1
fi
