#!/bin/sh
# Fails when a change touches shipped code without adding a CHANGELOG.md entry.
# Usage: check-changelog.sh <base git ref>
#
# Shipped code: Go sources (not tests), go.mod/go.sum, front-end sources,
# install scripts and deployment files. Docs, tests and CI changes are exempt.
set -eu

base="${1:?usage: check-changelog.sh <base git ref>}"
changed=$(git diff --name-only "$base"...HEAD)

shipped=$(printf '%s\n' "$changed" |
	grep -E '\.(go|js|svelte|html|css|sh|ps1)$|^go\.(mod|sum)$|^deploy/|Dockerfile' |
	grep -v -E '_test\.go$|^scripts/|^\.github/' || true)

if [ -z "$shipped" ]; then
	echo "changelog: no shipped code changed, entry not required"
	exit 0
fi
if printf '%s\n' "$changed" | grep -qx 'CHANGELOG.md'; then
	echo "changelog: entry found"
	exit 0
fi

echo "changelog: these files changed but CHANGELOG.md was not updated:" >&2
printf '  %s\n' $shipped >&2
echo "Add an entry under '## [Unreleased]' (https://keepachangelog.com/en/1.1.0/)" >&2
echo "or label the pull request 'skip-changelog' for pure refactors." >&2
exit 1
