#!/bin/sh
# Builds a server bundle: a folder with get.sh, the program for Linux servers and its
# checksums. Copy the folder to a server and run get.sh there; no published release is
# needed. The archives have the names and the content of a release.
#
# Usage: sh scripts/server-bundle.sh DIR
#
# Environment:
#   BUNDLE_ARCHES  processors to build for (default: "amd64 arm64")
set -eu

[ $# -eq 1 ] && [ -n "$1" ] || {
	echo "usage: sh scripts/server-bundle.sh DIR" >&2
	exit 1
}
target=$1
case "$target" in /*) ;; *) target="$PWD/$target" ;; esac
cd "$(dirname "$0")/.."

# Only a folder that this script has made before is replaced.
if [ -e "$target" ] && [ ! -f "$target/.server-bundle" ] && [ -n "$(ls -A "$target" 2>/dev/null)" ]; then
	echo "server-bundle: $target exists and is no server bundle, so it stays as it is; choose another folder" >&2
	exit 1
fi

commit=$(git rev-parse --short=7 HEAD)
version="0.0.0-$commit"
[ -z "$(git status --porcelain)" ] || version="$version-changed-$(date -u +%Y%m%d%H%M%S)"
date=$(git log -1 --format=%cI)
info=github.com/4r04x4t/YT2Aorg/internal/buildinfo

mkdir -p "$(dirname "$target")"
work=$(mktemp -d "$target.new.XXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 130' HUP INT TERM
mkdir "$work/bundle"

for arch in ${BUNDLE_ARCHES:-amd64 arm64}; do
	echo "server-bundle: building $version for linux/$arch"
	mkdir -p "$work/$arch/deploy"
	CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -p 1 -trimpath -buildvcs=false \
		-ldflags "-s -w -X $info.version=$version -X $info.commit=$commit -X $info.date=$date" \
		-o "$work/$arch/yt2aorg" ./cmd/yt2aorg
	cp LICENSE README.md CHANGELOG.md "$work/$arch/"
	cp deploy/install.sh "$work/$arch/deploy/"
	for folder in systemd openrc freebsd launchd; do cp -R "deploy/$folder" "$work/$arch/deploy/"; done
	tar -C "$work/$arch" --owner=0 --group=0 --numeric-owner -czf "$work/bundle/yt2aorg_${version}_linux_$arch.tar.gz" .
done

cp deploy/get.sh "$work/bundle/get.sh"
(cd "$work/bundle" && sha256sum yt2aorg_*.tar.gz get.sh >checksums.txt)
: >"$work/bundle/.server-bundle"
rm -rf "$target"
mv "$work/bundle" "$target"
chmod 0755 "$target"

echo "server-bundle: made $target"
echo "Copy the folder to the server and install it there:"
echo "  scp -r $target root@SERVER:yt2aorg-bundle"
echo "  ssh -t root@SERVER sh yt2aorg-bundle/get.sh"
