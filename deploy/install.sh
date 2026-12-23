#!/bin/sh
# YT2Aorg installer for Linux, macOS and FreeBSD.
#
# Downloads a yt2aorg release archive from GitHub, verifies its SHA-256
# checksum against the release's checksums.txt, and installs the binary.
# With --binary it installs a binary you built from source instead.
#
# Usage:
#   sh install.sh [--version vX.Y.Z | --binary FILE] [--bin-dir DIR] [--no-setup]
#                 [--service] [--dry-run]
#   sh install.sh --uninstall [--bin-dir DIR] [--service] [--dry-run]
#
# Environment:
#   YT2AORG_DOWNLOAD_URL  base URL that holds the release files
#                         (default: https://github.com/4r04x4t/YT2Aorg/releases/download/<version>)
#   YT2AORG_VERSION       same as --version
#   YT2AORG_BIN_DIR       same as --bin-dir
#
# Exit status: 0 installed, 3 no published release found, 1 any other error.
set -eu

REPO="4r04x4t/YT2Aorg"
NAME="yt2aorg"

version="${YT2AORG_VERSION:-latest}"
bin_dir="${YT2AORG_BIN_DIR:-}"
local_binary=""
run_setup=1
dry_run=0
uninstall=0
install_service=0
tmp_dir=""
os=""
# Set while a service is installed: where its templates are, which home its
# account uses and whether guided setup is finished, unfinished or skipped.
service_files=""
service_home=""
setup_state=skipped

say() { printf '%s\n' "yt2aorg-install: $*"; }
die() {
	printf '%s\n' "yt2aorg-install: error: $*" >&2
	exit 1
}

usage() {
	sed -n '2,19p' "$0" | sed 's/^# \{0,1\}//'
}

# no_release says how to go on when GitHub has no such release. Status 3 lets a
# caller tell this from a failed download or checksum.
no_release() {
	cat >&2 <<EOF
yt2aorg-install: error: $1
yt2aorg-install: nothing was installed. Build it from source instead; this needs
Go 1.27 or newer (https://go.dev/dl/):

  go install github.com/$REPO/cmd/$NAME@main

That puts $NAME into "\$(go env GOPATH)/bin", usually ~/go/bin. To run it as a
background service, install it from a source checkout (on macOS without sudo):

  git clone https://github.com/$REPO.git && cd YT2Aorg
  go build -o bin/$NAME ./cmd/$NAME
  sudo sh deploy/install.sh --binary bin/$NAME --service

EOF
	exit 3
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
		--binary)
			[ $# -ge 2 ] || die "--binary needs a file"
			local_binary="$2"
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
	[ -z "$local_binary" ] || [ "$version" = latest ] ||
		die "use either --version or --binary, not both"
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
# Status 4 means that the server answered 404: there is no such file. Any other
# failure, such as no network or a rate limit, is status 1.
fetch() {
	if command -v curl >/dev/null 2>&1; then
		answer=$(curl --fail --silent --show-error --location --proto '=https,file,http' --retry 3 \
			-w '%{http_code}' -o "$2" "$1") && return 0
		[ "$answer" != 404 ] || return 4
	elif command -v wget >/dev/null 2>&1; then
		# GNU wget and BusyBox name the answer only in their messages.
		LC_ALL=C wget -O "$2" "$1" 2>"$tmp_dir/wget.log" && return 0
		tail -n 3 "$tmp_dir/wget.log" >&2
		! grep -Eq '(ERROR|response|HTTP/[0-9.]+) 404' "$tmp_dir/wget.log" || return 4
	else
		die "curl or wget is required"
	fi
	return 1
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
	fetched=0
	fetch "https://api.github.com/repos/$REPO/releases/latest" "$api_file" || fetched=$?
	[ "$fetched" -ne 4 ] || no_release "no release has been published yet"
	[ "$fetched" -eq 0 ] ||
		die "GitHub did not name the latest release; try again later, or choose one with --version vX.Y.Z"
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

# download_release puts the verified release binary, and the service templates
# when they are needed, into tmp_dir.
download_release() {
	arch=$(detect_arch)
	resolve_version
	archive="${NAME}_${version#v}_${os}_${arch}.tar.gz"
	base_url="${YT2AORG_DOWNLOAD_URL:-https://github.com/$REPO/releases/download/$version}"

	say "installing $NAME $version for $os/$arch into $bin_dir"
	if [ "$dry_run" -eq 1 ]; then
		say "dry run: would download $base_url/$archive"
		return
	fi

	fetched=0
	fetch "$base_url/checksums.txt" "$tmp_dir/checksums.txt" || fetched=$?
	[ "$fetched" -ne 4 ] || [ -n "${YT2AORG_DOWNLOAD_URL:-}" ] ||
		no_release "release $version is not published: it has no checksums.txt"
	[ "$fetched" -eq 0 ] || die "cannot download checksums.txt of $version; try again later"
	fetch "$base_url/$archive" "$tmp_dir/$archive" || die "cannot download $archive; try again later"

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
			deploy/freebsd/newsyslog.conf \
			deploy/launchd/org.yt2aorg.server.plist; do
			tar -xzf "$tmp_dir/$archive" -C "$tmp_dir" "$asset"
		done
		service_files="$tmp_dir/deploy"
	fi
}

# use_local_binary takes a binary built from this source tree. The service
# templates are the ones next to this script.
use_local_binary() {
	[ -f "$local_binary" ] || die "$local_binary does not exist; build it with 'go build -o bin/$NAME ./cmd/$NAME' first"
	service_files=$(dirname "$0")
	[ "$install_service" -eq 0 ] || [ -f "$service_files/systemd/yt2aorg.service" ] ||
		die "the service files are not next to this script; run deploy/install.sh in a source checkout"
	say "installing the local build $local_binary into $bin_dir (no release checksum to verify)"
	[ "$dry_run" -eq 1 ] || cp "$local_binary" "$tmp_dir/$NAME"
}

# place_binary installs atomically: copy next to the target, then rename.
place_binary() {
	mkdir -p "$bin_dir"
	bin_dir=$(cd "$bin_dir" && pwd) # service definitions need an absolute path
	cp "$tmp_dir/$NAME" "$bin_dir/.$NAME.new"
	chmod 0755 "$bin_dir/.$NAME.new"
	mv -f "$bin_dir/.$NAME.new" "$bin_dir/$NAME"
	say "installed $("$bin_dir/$NAME" version)"

	case ":${PATH}:" in
	*":$bin_dir:"*) ;;
	*) say "note: $bin_dir is not on your PATH; add it to your shell profile" ;;
	esac
}

install_yt2aorg() {
	os=$(detect_os)
	[ "$install_service" -eq 0 ] || [ "$dry_run" -eq 1 ] || check_service_support
	if [ -n "$local_binary" ]; then
		use_local_binary
	else
		download_release
	fi
	if [ "$dry_run" -eq 1 ]; then
		[ "$install_service" -eq 0 ] || say "dry run: would install the native $os service"
		return
	fi

	place_binary
	[ "$install_service" -eq 0 ] || prepare_service_home
	[ "$run_setup" -eq 0 ] || run_setup_command
	if [ "$install_service" -eq 1 ]; then
		say "starting the service; a running server restarts, which interrupts its current downloads and recordings"
		install_unix_service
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

has_systemd() {
	[ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1
}

need_root_service() {
	[ "$(id -u)" -eq 0 ] || die "--service on $1 needs root; run the installer with sudo"
}

# check_service_support stops before anything is downloaded or changed when the
# service cannot be installed.
check_service_support() {
	case "$os" in
	linux)
		need_root_service Linux
		has_systemd || command -v rc-update >/dev/null 2>&1 ||
			die "no supported Linux service manager found (systemd or OpenRC)"
		;;
	freebsd) need_root_service FreeBSD ;;
	darwin)
		[ "$(id -u)" -ne 0 ] || die "--service on macOS installs a user LaunchAgent; run without sudo"
		;;
	esac
}

# prepare_service_home creates the service account and its private home. Root
# never changes files inside that home: the account could have planted links to
# system files there.
prepare_service_home() {
	case "$os" in
	linux) service_home=/var/lib/yt2aorg ;;
	freebsd) service_home=/var/db/yt2aorg ;;
	darwin) service_home="${HOME:?HOME is not set}/Library/Application Support/yt2aorg" ;;
	esac
	[ "$os" = darwin ] || ensure_yt2aorg_user "$service_home"
	mkdir -p "$service_home"
	chmod 0700 "$service_home"
	[ "$os" = darwin ] || chown yt2aorg:yt2aorg "$service_home"
}

# report_foreign_files names files the service account may be unable to read,
# such as a token file that root created. A file with a second link is left out:
# it may be a system file, and changing its owner would give that away.
report_foreign_files() {
	foreign=$(find "$service_home" ! -user yt2aorg \( -type d -o -type f -links 1 \) 2>/dev/null |
		LC_ALL=C tr -cd '\n -~' | head -n 10)
	[ -n "$foreign" ] || return 0
	say "these files do not belong to the service account, which may be unable to read them:"
	printf '  %s\n' "$foreign"
	say "to fix one, run as root: chown -h yt2aorg:yt2aorg FILE"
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

# report_service tells whether the installed service $1 can already work.
report_service() {
	[ "$os" = darwin ] || report_foreign_files
	case "$setup_state" in
	finished)
		say "installed and started $1"
		return
		;;
	skipped) say "installed and started $1; its setup was skipped" ;;
	*) say "installed $1, but setup is not finished" ;;
	esac
	say "without yt-dlp and Internet Archive keys the server stops and is started again every 10 seconds"
	[ "$os" = darwin ] && as=yourself || as=root
	say "finish its setup in a terminal with this command (as $as):"
	printf '  %s "%s"\n' "$(service_shell)" "$(service_command setup)"
}

install_linux_service() {
	if has_systemd; then
		mkdir -p /etc/systemd/system
		render_service "$service_files/systemd/yt2aorg.service" \
			/etc/systemd/system/yt2aorg.service "$service_home" 0644
		systemctl daemon-reload
		systemctl enable yt2aorg.service
		# "enable --now" would leave a running old version in place.
		systemctl restart yt2aorg.service
		report_service "systemd service yt2aorg.service"
		return
	fi
	mkdir -p /etc/init.d
	render_service "$service_files/openrc/yt2aorg" /etc/init.d/yt2aorg "$service_home" 0755
	rc-update add yt2aorg default
	rc-service yt2aorg restart
	report_service "OpenRC service yt2aorg"
}

install_freebsd_service() {
	# Stop with the script that started the server; a newer one may track
	# another process.
	[ ! -x /usr/local/etc/rc.d/yt2aorg ] || service yt2aorg onestop >/dev/null 2>&1 || true
	mkdir -p /usr/local/etc/rc.d /usr/local/etc/newsyslog.conf.d
	render_service "$service_files/freebsd/yt2aorg" /usr/local/etc/rc.d/yt2aorg "$service_home" 0755
	render_service "$service_files/freebsd/newsyslog.conf" \
		/usr/local/etc/newsyslog.conf.d/yt2aorg.conf "$service_home" 0644
	grep -qx 'yt2aorg_enable="YES"' /etc/rc.conf 2>/dev/null ||
		sysrc -f /etc/rc.conf yt2aorg_enable=YES >/dev/null
	service yt2aorg start
	report_service "FreeBSD service yt2aorg (log: /var/log/yt2aorg.log)"
}

install_macos_service() {
	agent="gui/$(id -u)/org.yt2aorg.server"
	plist="$HOME/Library/LaunchAgents/org.yt2aorg.server.plist"
	mkdir -p "$HOME/Library/LaunchAgents" "$HOME/Library/Logs"
	chmod 0700 "$HOME/Library/LaunchAgents"
	touch "$HOME/Library/Logs/yt2aorg.log"
	chmod 0600 "$HOME/Library/Logs/yt2aorg.log"
	render_service "$service_files/launchd/org.yt2aorg.server.plist" "$plist" "$HOME" 0600
	launchctl bootout "gui/$(id -u)" "$plist" >/dev/null 2>&1 || true
	# bootout returns before the old server has stopped, and bootstrap fails
	# until then.
	waited=0
	while launchctl print "$agent" >/dev/null 2>&1 && [ "$waited" -lt 30 ]; do
		sleep 1
		waited=$((waited + 1))
	done
	launchctl bootstrap "gui/$(id -u)" "$plist"
	report_service "launchd agent org.yt2aorg.server (log: ~/Library/Logs/yt2aorg.log)"
}

install_unix_service() {
	case "$os" in
	linux) install_linux_service ;;
	freebsd) install_freebsd_service ;;
	darwin) install_macos_service ;;
	esac
}

# service_shell prints the command that runs one shell command line as the
# service's account, in the foreground and on this terminal. The account has no
# login shell; FreeBSD's su -m uses root's shell instead.
service_shell() {
	case "$os" in
	darwin) echo "/bin/sh -c" ;;
	freebsd) echo "su -m yt2aorg -c" ;;
	*)
		if command -v runuser >/dev/null 2>&1; then
			echo "runuser -u yt2aorg -- /bin/sh -c"
		else
			echo "su yt2aorg -s /bin/sh -c"
		fi
		;;
	esac
}

# service_command prints the command line that runs yt2aorg with the given
# plain arguments and the same home, keys and PATH as the service. It leaves the
# current directory, which the account may not enter, and must stay valid for
# csh, the root shell of older FreeBSD systems.
service_command() {
	account_home="$service_home"
	path=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
	if [ "$os" = darwin ]; then
		account_home="$HOME"
		path=/opt/homebrew/bin:/usr/local/bin:/opt/local/bin:/usr/bin:/bin:/usr/sbin:/sbin
	fi
	printf '%s' "cd / && env HOME=$(shell_quote "$account_home") YT2AORG_HOME=$(shell_quote "$service_home")" \
		" IA_CONFIG_FILE=$(shell_quote "$service_home/ia.ini") PATH=$(shell_quote "$path")" \
		" $(shell_quote "$bin_dir/$NAME") $*"
}

# run_setup_program runs "yt2aorg setup" with the given plain flags, for a
# service as its own account: root must not run tools from the service home.
run_setup_program() {
	if [ "$install_service" -eq 0 ]; then
		"$bin_dir/$NAME" setup "$@"
		return
	fi
	# shellcheck disable=SC2046 # the account switch is several words
	$(service_shell) "$(service_command setup "$@")"
}

setup_available() {
	"$bin_dir/$NAME" setup --help >/dev/null 2>&1
}

# run_setup_command starts "yt2aorg setup" after a successful install. It asks
# questions only when stdin and stdout are terminals; otherwise it installs the
# tools without asking for keys. A failing setup never fails the install.
run_setup_command() {
	if ! setup_available; then
		say "this version has no 'setup' command yet; skipping guided setup"
		return 0
	fi
	if [ -t 0 ] && [ -t 1 ]; then
		say "running guided setup (yt-dlp, Deno, Internet Archive keys)"
		set --
	else
		say "no terminal: running setup without questions (yt-dlp, Deno; no keys)"
		set -- --non-interactive --skip-keys
	fi
	setup_state=finished
	run_setup_program "$@" || setup_state=unfinished
	[ "$setup_state" = finished ] || [ "$install_service" -eq 1 ] ||
		say "setup did not finish; the binary is installed. Run '$bin_dir/$NAME setup' again in a terminal to finish it"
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
		if has_systemd; then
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
		rm -f /usr/local/etc/rc.d/yt2aorg /usr/local/etc/newsyslog.conf.d/yt2aorg.conf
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
		install_yt2aorg
	fi
}

main "$@"
