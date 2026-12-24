#!/bin/sh
# YT2Aorg installer for Linux, macOS and FreeBSD.
#
# Downloads a yt2aorg release archive from GitHub, verifies its SHA-256
# checksum against the release's checksums.txt, and installs the binary.
#
# Usage:
#   sh install.sh [--version vX.Y.Z] [--bin-dir DIR] [--no-setup] [--service] [--dry-run]
#   sh install.sh --uninstall [--bin-dir DIR] [--service]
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
install_service=0
service_home=
tmp_dir=""

say() { printf '%s\n' "yt2aorg-install: $*"; }
die() {
	printf '%s\n' "yt2aorg-install: error: $*" >&2
	exit 1
}

usage() {
	sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'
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
		--service) install_service=1 && shift ;;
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
		[ "$install_service" -eq 0 ] || say "dry run: would install the native $os service"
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
	if [ "$install_service" -eq 1 ]; then
		for asset in \
			deploy/systemd/yt2aorg.service \
			deploy/openrc/yt2aorg \
			deploy/freebsd/yt2aorg \
			deploy/launchd/org.yt2aorg.server.plist; do
			tar -xzf "$tmp_dir/$archive" -C "$tmp_dir" "$asset"
		done
	fi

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
		[ "$install_service" -eq 0 ] || prepare_unix_service "$os"
		run_setup_command
	fi
	if [ "$install_service" -eq 1 ]; then
		prepare_unix_service "$os"
		[ "$os" = darwin ] || chown -R yt2aorg:yt2aorg "$service_home"
		install_unix_service "$os"
	fi
}

# sed_replacement escapes text used on the replacement side of a sed command.
sed_replacement() {
	printf '%s' "$1" | sed 's/[\\&|]/\\&/g'
}

# shell_quote returns one single-quoted POSIX shell word.
shell_quote() {
	printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\"'\"'/g")"
}

# render_service installs one shipped service template with the actual binary
# and home paths. YT2Aorg is never evaluated by a shell.
render_service() {
	source="$1"
	destination="$2"
	home="$3"
	mode="$4"
	binary_replacement=$(sed_replacement "$bin_dir/$NAME")
	home_replacement=$(sed_replacement "$home")
	sed \
		-e "s|__BINARY__|$binary_replacement|g" \
		-e "s|__HOME__|$home_replacement|g" \
		"$source" >"$destination.new"
	chmod "$mode" "$destination.new"
	mv -f "$destination.new" "$destination"
}

need_root_service() {
	[ "$(id -u)" -eq 0 ] || die "--service on $1 needs root; run the installer with sudo"
}

prepare_unix_service() {
	case "$1" in
	linux)
		need_root_service Linux
		service_home=/var/lib/yt2aorg
		ensure_yt2aorg_user "$service_home"
		;;
	freebsd)
		need_root_service FreeBSD
		service_home=/var/db/yt2aorg
		ensure_yt2aorg_user "$service_home"
		;;
	darwin)
		[ "$(id -u)" -ne 0 ] || die "--service on macOS installs a user LaunchAgent; run without sudo"
		service_home="${HOME:?HOME is not set}/Library/Application Support/yt2aorg"
		;;
	*)
		die "--service is not supported on $1"
		;;
	esac
	mkdir -p "$service_home"
	chmod 0700 "$service_home"
	[ "$1" = darwin ] || chown yt2aorg:yt2aorg "$service_home"
}

ensure_yt2aorg_user() {
	home="$1"
	if ! getent group yt2aorg >/dev/null 2>&1; then
		if command -v groupadd >/dev/null 2>&1; then
			groupadd --system yt2aorg
		elif command -v pw >/dev/null 2>&1; then
			pw groupadd yt2aorg
		elif command -v addgroup >/dev/null 2>&1; then
			addgroup -S yt2aorg
		fi
	fi
	if id yt2aorg >/dev/null 2>&1; then
		return
	fi
	if command -v useradd >/dev/null 2>&1; then
		shell=/usr/sbin/nologin
		[ -x "$shell" ] || shell=/sbin/nologin
		useradd --system --gid yt2aorg --home-dir "$home" --create-home --shell "$shell" yt2aorg
	elif command -v pw >/dev/null 2>&1; then
		pw useradd yt2aorg -g yt2aorg -d "$home" -m -s /usr/sbin/nologin
	elif command -v adduser >/dev/null 2>&1; then
		adduser -S -D -H -G yt2aorg -h "$home" -s /sbin/nologin yt2aorg
	else
		die "cannot create the yt2aorg service user (useradd, pw or adduser is required)"
	fi
}

install_linux_service() {
	need_root_service Linux
	home=/var/lib/yt2aorg
	ensure_yt2aorg_user "$home"
	mkdir -p "$home"
	chown yt2aorg:yt2aorg "$home"
	chmod 0700 "$home"
	if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
		mkdir -p /etc/systemd/system
		render_service "$tmp_dir/deploy/systemd/yt2aorg.service" \
			/etc/systemd/system/yt2aorg.service "$home" 0644
		systemctl daemon-reload
		systemctl enable --now yt2aorg.service
		say "installed and started systemd service yt2aorg.service"
		return
	fi
	if command -v rc-update >/dev/null 2>&1; then
		mkdir -p /etc/init.d
		render_service "$tmp_dir/deploy/openrc/yt2aorg" /etc/init.d/yt2aorg "$home" 0755
		rc-update add yt2aorg default
		rc-service yt2aorg restart
		say "installed and started OpenRC service yt2aorg"
		return
	fi
	die "no supported Linux service manager found (systemd or OpenRC)"
}

install_freebsd_service() {
	need_root_service FreeBSD
	home=/var/db/yt2aorg
	ensure_yt2aorg_user "$home"
	mkdir -p "$home"
	chown yt2aorg:yt2aorg "$home"
	chmod 0700 "$home"
	render_service "$tmp_dir/deploy/freebsd/yt2aorg" \
		/usr/local/etc/rc.d/yt2aorg "$home" 0755
	grep -qx 'yt2aorg_enable="YES"' /etc/rc.conf 2>/dev/null ||
		sysrc -f /etc/rc.conf yt2aorg_enable=YES >/dev/null
	service yt2aorg restart
	say "installed and started FreeBSD service yt2aorg"
}

install_macos_service() {
	[ "$(id -u)" -ne 0 ] || die "--service on macOS installs a user LaunchAgent; run without sudo"
	home="${HOME:?HOME is not set}"
	plist="$home/Library/LaunchAgents/org.yt2aorg.server.plist"
	mkdir -p "$home/Library/LaunchAgents" "$home/Library/Application Support/yt2aorg" "$home/Library/Logs"
	chmod 0700 "$home/Library/LaunchAgents" "$home/Library/Application Support/yt2aorg"
	touch "$home/Library/Logs/yt2aorg.log"
	chmod 0600 "$home/Library/Logs/yt2aorg.log"
	render_service "$tmp_dir/deploy/launchd/org.yt2aorg.server.plist" "$plist" "$home" 0600
	launchctl bootout "gui/$(id -u)" "$plist" >/dev/null 2>&1 || true
	launchctl bootstrap "gui/$(id -u)" "$plist"
	say "installed and started launchd agent org.yt2aorg.server"
}

install_unix_service() {
	case "$1" in
	linux) install_linux_service ;;
	freebsd) install_freebsd_service ;;
	darwin) install_macos_service ;;
	*) die "--service is not supported on $1" ;;
	esac
}

# run_setup_command starts "yt2aorg setup" after a successful install. It asks
# questions only when stdin and stdout are terminals; otherwise it installs the
# tools without asking for keys. A failing setup never fails the install.
run_setup_program() {
	if [ "$install_service" -eq 1 ] && [ "$os" != darwin ]; then
		if command -v runuser >/dev/null 2>&1; then
			runuser -u yt2aorg -- env HOME="$service_home" YT2AORG_HOME="$service_home" \
				IA_CONFIG_FILE="$service_home/ia.ini" "$bin_dir/$NAME" "$@"
			return
		fi
		if command -v daemon >/dev/null 2>&1; then
			daemon -f -u yt2aorg env HOME="$service_home" YT2AORG_HOME="$service_home" \
				IA_CONFIG_FILE="$service_home/ia.ini" "$bin_dir/$NAME" "$@"
			return
		fi
		[ -x /bin/sh ] || return 1
		quoted_home=$(shell_quote "$service_home")
		quoted_ia=$(shell_quote "$service_home/ia.ini")
		quoted_bin=$(shell_quote "$bin_dir/$NAME")
		setup_flags=
		[ -t 0 ] && [ -t 1 ] || setup_flags="--non-interactive --skip-keys"
		su yt2aorg -s /bin/sh -c \
			"exec env HOME=$quoted_home YT2AORG_HOME=$quoted_home IA_CONFIG_FILE=$quoted_ia $quoted_bin setup $setup_flags"
		return
	fi
	if [ "$install_service" -eq 1 ]; then
		env HOME="$service_home" YT2AORG_HOME="$service_home" \
			IA_CONFIG_FILE="$service_home/ia.ini" "$bin_dir/$NAME" "$@"
		return
	fi
	"$bin_dir/$NAME" "$@"
}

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
	if run_setup_program "$@"; then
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

uninstall_unix_service() {
	os=$(detect_os)
	if [ "$dry_run" -eq 1 ]; then
		say "dry run: would remove the native $os service"
		return
	fi
	case "$os" in
	linux)
		need_root_service Linux
		if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
			systemctl disable --now yt2aorg.service >/dev/null 2>&1 || true
			rm -f /etc/systemd/system/yt2aorg.service
			systemctl daemon-reload
		elif command -v rc-service >/dev/null 2>&1; then
			rc-service yt2aorg stop >/dev/null 2>&1 || true
			rc-update del yt2aorg default >/dev/null 2>&1 || true
			rm -f /etc/init.d/yt2aorg
		fi
		;;
	freebsd)
		need_root_service FreeBSD
		service yt2aorg stop >/dev/null 2>&1 || true
		sysrc -x yt2aorg_enable >/dev/null 2>&1 || true
		rm -f /usr/local/etc/rc.d/yt2aorg
		;;
	darwin)
		plist="${HOME:?HOME is not set}/Library/LaunchAgents/org.yt2aorg.server.plist"
		launchctl bootout "gui/$(id -u)" "$plist" >/dev/null 2>&1 || true
		rm -f "$plist"
		;;
	esac
	say "removed the native $os service; data was left in place"
}

main() {
	parse_args "$@"
	[ -n "$bin_dir" ] || bin_dir=$(default_bin_dir)
	tmp_dir=$(mktemp -d 2>/dev/null || mktemp -d -t yt2aorg)
	if [ "$uninstall" -eq 1 ]; then
		[ "$install_service" -eq 0 ] || uninstall_unix_service
		uninstall_binary
	else
		install_binary
	fi
}

main "$@"
