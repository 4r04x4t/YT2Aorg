#!/bin/sh
# Runs the tests with the race detector and fails when statement coverage of
# the gated packages is below the threshold.
#
# Gated packages: everything under ./internal/ except the import paths matched
# by a regular expression listed in .coverage-exclude (thin adapters that are
# covered by integration tests instead). cmd/ is never gated.
#
# Environment:
#   COVERAGE_THRESHOLD  minimum total coverage in percent (default 90)
#   COVERAGE_PROFILE    profile output path (default coverage.out)
set -eu

threshold="${COVERAGE_THRESHOLD:-90}"
profile="${COVERAGE_PROFILE:-coverage.out}"
exclude_file=".coverage-exclude"

packages=$(go list ./internal/...)
if [ -s "$exclude_file" ]; then
	packages=$(printf '%s\n' "$packages" | grep -v -E -f "$exclude_file" || true)
fi
if [ -z "$packages" ]; then
	echo "coverage: no packages to check" >&2
	exit 1
fi

# shellcheck disable=SC2086 # word splitting of the package list is intended
go test -race -timeout 20m -covermode=atomic -coverprofile="$profile" $packages

total=$(go tool cover -func="$profile" | awk '/^total:/ { sub("%", "", $3); print $3 }')
echo "coverage: ${total}% (threshold ${threshold}%)"
awk -v total="$total" -v threshold="$threshold" 'BEGIN { exit (total + 0 >= threshold + 0) ? 0 : 1 }' || {
	echo "coverage: below threshold" >&2
	exit 1
}
