#!/bin/sh
# Verifies that a version can be released from the current commit and prints
# its release notes. Nothing is tagged, pushed or published.
#
# Checks: the version is x.y.z (optionally with a suffix such as -rc.1), the
# working tree is clean, the tag is unused or already points at this commit,
# and CHANGELOG.md has a dated section for the version that is not empty.
#
# Usage: release-check.sh <version, with or without a leading v>
# The release workflow runs the same check on the pushed tag.
set -eu

fail() {
	printf 'release-check: %s\n' "$1" >&2
	exit 1
}

version="${1:-}"
[ -n "$version" ] || fail "a version is required: make release-check VERSION=x.y.z"
version="${version#v}"
tag="v$version"

number='(0|[1-9][0-9]*)'
suffix='(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?'
# grep checks every line on its own, so a line break must be refused first.
case "$version" in
*[!0-9A-Za-z.-]*) fail "'$version' is not a version like 1.2.3 or 1.2.3-rc.1" ;;
esac
printf '%s\n' "$version" | grep -Eqx "$number\.$number\.$number$suffix" ||
	fail "'$version' is not a version like 1.2.3 or 1.2.3-rc.1"

cd "$(dirname "$0")/.."

changes=$(git status --porcelain)
[ -z "$changes" ] || fail "the working tree is not clean; commit, move or git-ignore these files:
$changes"

head=$(git rev-parse HEAD)
tagged=$(git rev-parse -q --verify "refs/tags/$tag^{commit}" || true)
if [ -n "$tagged" ] && [ "$tagged" != "$head" ]; then
	fail "$tag already names another commit ($tagged); never move a pushed tag, choose the next version"
fi

day='[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
escaped=$(printf '%s' "$version" | sed 's/\./\\./g')
grep -Eq "^## \[$escaped\] - $day\$" CHANGELOG.md ||
	fail "CHANGELOG.md has no heading '## [$version] - YYYY-MM-DD'; move the entries from [Unreleased] into it"

notes=$(sh scripts/changelog-extract.sh "$version" CHANGELOG.md) ||
	fail "the release notes for $version cannot be read from CHANGELOG.md"

printf 'release-check: %s can be released from %s; its release notes:\n' "$tag" "$head" >&2
printf '%s\n' "$notes"
