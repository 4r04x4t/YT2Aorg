#!/bin/sh
# YT2Aorg installer for Linux, macOS and FreeBSD.
#
# Downloads a yt2aorg release archive from GitHub, verifies its SHA-256
# checksum against the release's checksums.txt, and installs the binary.
#
# Usage:
#   sh install.sh [--version vX.Y.Z] [--bin-dir DIR] [--no-setup] [--dry-run]
#   sh install.sh --uninstall [--bin-dir DIR]
#
# Environment:
#   YT2AORG_DOWNLOAD_URL  base URL that holds the release files
#                         (default: https://github.com/4r04x4t/YT2Aorg/releases/download/<version>)
#   YT2AORG_VERSION       same as --version
#   YT2AORG_BIN_DIR       same as --bin-dir
set -eu

REPO="4r04x4t/YT2Aorg"
NAME="yt2aorg"

version="${YT2AORG_VERSION:-latest}"
bin_dir="${YT2AORG_BIN_DIR:-}"
run_setup=1
dry_run=0
uninstall=0
tmp_dir=""

say() { printf '%s\n' "yt2aorg-install: $*"; }
die() {
	printf '%s\n' "yt2aorg-install: error: $*" >&2
	exit 1
}

usage() {
	sed -n '2,17p' "$0" | sed 's/^# \{0,1\}//'
}

cleanup() {
	if [ -n "$tmp_dir" ] && [ -d "$tmp_dir" ]; then
		rm -rf "$tmp_dir"
	fi
}
trap cleanup EXIT INT TERM

parse_args() {
	while [ $# -gt 0 ]; do
		case "$1" in
		--version)
			[ $# -ge 2 ] || die "--version needs a value"
			version="$2"
			shift 2
			;;
		--bin-dir)
			[ $# -ge 2 ] || die "--bin-dir needs a value"
			bin_dir="$2"
			shift 2
			;;
		--no-setup) run_setup=0 && shift ;;
		--dry-run) dry_run=1 && shift ;;
		--uninstall) uninstall=1 && shift ;;
		-h | --help) usage && exit 0 ;;
		*) die "unknown option: $1 (see --help)" ;;
		esac
	done
}

# detect_os prints the GoReleaser OS name.
detect_os() {
	case "$(uname -s)" in
	Linux) echo linux ;;
	Darwin) echo darwin ;;
	FreeBSD) echo freebsd ;;
	*) die "unsupported operating system: $(uname -s) (Windows: use install.ps1)" ;;
	esac
}

# detect_arch prints the GoReleaser architecture name.
detect_arch() {
	case "$(uname -m)" in
	x86_64 | amd64) echo amd64 ;;
	aarch64 | arm64) echo arm64 ;;
	*) die "unsupported CPU architecture: $(uname -m) (supported: amd64, arm64)" ;;
	esac
}

# default_bin_dir picks a directory on PATH that does not need a password when
# possible.
default_bin_dir() {
	if [ "$(id -u)" -eq 0 ]; then
		echo /usr/local/bin
	else
		echo "${HOME:?HOME is not set}/.local/bin"
	fi
}

# fetch URL FILE downloads URL to FILE with curl or wget, failing on HTTP errors.
fetch() {
	if command -v curl >/dev/null 2>&1; then
		curl --fail --silent --show-error --location --proto '=https,file,http' --retry 3 -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget --quiet -O "$2" "$1"
	else
		die "curl or wget is required"
	fi
}

# resolve_version turns "latest" into the newest release tag.
resolve_version() {
	if [ "$version" != "latest" ]; then
		case "$version" in
		v*) ;;
		*) version="v$version" ;;
		esac
		return
	fi
	[ -z "${YT2AORG_DOWNLOAD_URL:-}" ] || die "--version is required with YT2AORG_DOWNLOAD_URL"
	api_file="$tmp_dir/latest.json"
	fetch "https://api.github.com/repos/$REPO/releases/latest" "$api_file" ||
		die "cannot query the latest release (no release published yet?)"
	version=$(sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' "$api_file" | head -n 1)
	[ -n "$version" ] || die "cannot read the latest release tag"
}

# sha256 prints the SHA-256 of a file using whatever tool the system has.
sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	elif command -v sha256 >/dev/null 2>&1; then
		sha256 -q "$1"
	else
		die "no SHA-256 tool found (sha256sum, shasum or sha256)"
	fi
}

install_binary() {
	os=$(detect_os)
	arch=$(detect_arch)
	resolve_version
	plain_version="${version#v}"
	archive="${NAME}_${plain_version}_${os}_${arch}.tar.gz"
	base_url="${YT2AORG_DOWNLOAD_URL:-https://github.com/$REPO/releases/download/$version}"

	say "installing $NAME $version for $os/$arch into $bin_dir"
	if [ "$dry_run" -eq 1 ]; then
		say "dry run: would download $base_url/$archive"
		return
	fi

	fetch "$base_url/checksums.txt" "$tmp_dir/checksums.txt" || die "cannot download checksums.txt"
	fetch "$base_url/$archive" "$tmp_dir/$archive" || die "cannot download $archive"

	expected=$(awk -v f="$archive" '$2 == f || $2 == "*" f {print $1}' "$tmp_dir/checksums.txt")
	[ -n "$expected" ] || die "$archive is not listed in checksums.txt"
	actual=$(sha256 "$tmp_dir/$archive")
	[ "$expected" = "$actual" ] || die "checksum mismatch for $archive (expected $expected, got $actual)"
	say "checksum verified"

	# Extract only the binary; reject archives with unexpected paths.
	tar -tzf "$tmp_dir/$archive" | grep -qx "$NAME" || die "$archive does not contain $NAME"
	tar -xzf "$tmp_dir/$archive" -C "$tmp_dir" "$NAME"

	mkdir -p "$bin_dir"
	# Install atomically: copy next to the target, then rename.
	cp "$tmp_dir/$NAME" "$bin_dir/.$NAME.new"
	chmod 0755 "$bin_dir/.$NAME.new"
	mv -f "$bin_dir/.$NAME.new" "$bin_dir/$NAME"
	say "installed $("$bin_dir/$NAME" version)"

	case ":${PATH}:" in
	*":$bin_dir:"*) ;;
	*) say "note: $bin_dir is not on your PATH; add it to your shell profile" ;;
	esac

	if [ "$run_setup" -eq 1 ]; then
		run_setup_command
	fi
}

# run_setup_command starts "yt2aorg setup" after a successful install. It asks
# questions only when stdin and stdout are terminals; otherwise it installs the
# tools without asking for keys. A failing setup never fails the install.
run_setup_command() {
	if ! "$bin_dir/$NAME" setup --help >/dev/null 2>&1; then
		say "this version has no 'setup' command yet; skipping guided setup"
		return 0
	fi
	if [ -t 0 ] && [ -t 1 ]; then
		say "running guided setup (yt-dlp, Deno, Internet Archive keys)"
		set -- setup
	else
		say "no terminal: running setup without questions (yt-dlp, Deno; no keys)"
		set -- setup --non-interactive --skip-keys
	fi
	if "$bin_dir/$NAME" "$@"; then
		return 0
	fi
	say "setup did not finish; the binary is installed. Run '$NAME setup' again in a terminal to finish it"
	return 0
}

uninstall_binary() {
	target="$bin_dir/$NAME"
	if [ ! -e "$target" ]; then
		say "nothing to remove at $target"
		return
	fi
	if [ "$dry_run" -eq 1 ]; then
		say "dry run: would remove $target"
		return
	fi
	rm -f "$target"
	say "removed $target (configuration and data directories were left in place)"
}

main() {
	parse_args "$@"
	[ -n "$bin_dir" ] || bin_dir=$(default_bin_dir)
	tmp_dir=$(mktemp -d 2>/dev/null || mktemp -d -t yt2aorg)
	if [ "$uninstall" -eq 1 ]; then
		uninstall_binary
	else
		install_binary
	fi
}

main "$@"
