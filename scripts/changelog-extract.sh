#!/bin/sh
# Prints the body of one version's section from CHANGELOG.md (Keep a Changelog
# format), for use as release notes.
# Usage: changelog-extract.sh <version without leading v> [changelog file]
set -eu

version="${1:?usage: changelog-extract.sh <version> [changelog file]}"
file="${2:-CHANGELOG.md}"

notes=$(awk -v version="$version" '
	/^## \[/ {
		if (found) exit
		if (index($0, "## [" version "]") == 1) { found = 1; next }
	}
	/^\[[^]]+\]: / { if (found) exit }
	found { print }
' "$file")

if [ -z "$(printf '%s' "$notes" | tr -d '[:space:]')" ]; then
	echo "changelog: no section for version $version in $file" >&2
	exit 1
fi
printf '%s\n' "$notes"
