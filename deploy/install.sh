#!/bin/sh
# YT2Aorg installer for Linux, macOS and FreeBSD.
#
# Downloads a yt2aorg release archive from GitHub, verifies its SHA-256
# checksum against the release's checksums.txt, and installs the binary.
# With --binary it installs a binary you built from source instead.
#
# Usage:
#   sh install.sh [--version vX.Y.Z | --binary FILE] [--bin-dir DIR] [--no-setup]
#                 [--service [--take-over PATH] [--wait | --interrupt]] [--dry-run]
#   sh install.sh --uninstall [--bin-dir DIR] [--service] [--wait | --interrupt] [--dry-run]
#   sh install.sh --check [--bin-dir DIR] [--service]
#
#   --take-over PATH  continue with the jobs and channels of an old data folder or backup
#   --wait            when an upload or a recording runs, wait for its end
#   --interrupt       cut it off, without a question
#
# For an installed service on Linux, where this script is also the command
# yt2aorg-server:
#   --logs [--output FILE]   make a file for developers, without keys, logins and names
#   --rollback               go back to the version before the last update
#                            [--forget-newer-jobs | --dry-run]
#   --remove-everything      delete the program, the service and all its data. It shows
#                            the list and asks first [--dry-run | --yes-delete-everything]
#
# Environment:
#   YT2AORG_DOWNLOAD_URL  base URL that holds the release files
#                         (default: https://github.com/4r04x4t/YT2Aorg/releases/download/<version>)
#   YT2AORG_VERSION       same as --version
#   YT2AORG_BIN_DIR       same as --bin-dir
#
# Exit status: 0 done, 3 no published release found, 1 any other error.
# With --check: 0 ready, 3 something is missing, 1 any other error.
set -eu

REPO="4r04x4t/YT2Aorg"
NAME="yt2aorg"
SERVICE_HELP="https://github.com/$REPO/blob/main/docs/deploy/install-script.md#commands-for-the-service"

version="${YT2AORG_VERSION:-latest}"
bin_dir="${YT2AORG_BIN_DIR:-}"
local_binary=""
run_setup=1
dry_run=0
uninstall=0
check=0
install_service=0
tmp_dir=""
new_binary=""
os=""
# Set while a service is installed: where its templates are, which home its
# account uses, whether guided setup is finished, unfinished or skipped, and
# whether it installed the first yt-dlp of the service.
service_files=""
service_home=""
setup_state=skipped
first_tools=0
# care: logs, rollback or remove, for an installed service. busy_policy: what to do
# with an upload or a recording that runs, empty to ask. state_saved: the folder with
# the backup of this run. service_stopped: 1 while this script has stopped the server.
# program: the program that run_program starts, empty for the installed one.
care="" output="" take_over="" busy_policy="" state_saved="" program=""
delete_confirmed=0 forget_newer=0 service_stopped=0 keys_asked=0
backup_root=/var/backups/yt2aorg
helper=/usr/local/sbin/yt2aorg-server
needrestart_dir=/etc/needrestart/conf.d
needrestart_rule=$needrestart_dir/50-yt2aorg-service.conf
# This script and the files it writes hold this line. Only such files are deleted.
owner_mark="Written by the YT2Aorg installer"

say() { printf '%s\n' "yt2aorg-install: $*"; }
die() {
	printf '%s\n' "yt2aorg-install: error: $*" >&2
	exit 1
}

usage() {
	sed -n '2,/^set -eu$/p' "$0" | sed -e '$d' -e 's/^# \{0,1\}//'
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
	if [ "$service_stopped" -eq 1 ]; then
		service_stopped=0
		say "starting the server again"
		control_service start || say "the server does not start; see $SERVICE_HELP"
	fi
	[ -z "$new_binary" ] || rm -f "$new_binary"
	if [ -n "$tmp_dir" ] && [ -d "$tmp_dir" ]; then
		rm -rf "$tmp_dir"
	fi
}
# A second Ctrl-C must not stop the clean-up.
trap 'trap "" HUP INT TERM; cleanup' EXIT
# Without the exit the script would go on after Ctrl-C, without its files.
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 1' PIPE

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
		--check) check=1 && shift ;;
		--logs) care=logs install_service=1 && shift ;;
		--rollback) care=rollback install_service=1 && shift ;;
		--remove-everything) care=remove install_service=1 && shift ;;
		--yes-delete-everything) delete_confirmed=1 && shift ;;
		--forget-newer-jobs) forget_newer=1 && shift ;;
		--wait) busy_policy="wait" && shift ;;
		--interrupt) busy_policy="interrupt" && shift ;;
		--output)
			[ $# -ge 2 ] || die "--output needs a file"
			output="$2"
			shift 2
			;;
		--take-over)
			[ $# -ge 2 ] || die "--take-over needs the data folder of the old server, or a backup"
			take_over="$2"
			shift 2
			;;
		-h | --help) usage && exit 0 ;;
		*) die "unknown option: $1 (see --help)" ;;
		esac
	done
	[ -z "$local_binary" ] || [ "$version" = latest ] ||
		die "use either --version or --binary, not both"
	[ -z "$take_over" ] || [ "$install_service" -eq 1 ] || die "--take-over is for the service; add --service"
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
	say "installing the program $local_binary into $bin_dir (this script has no checksum to compare it with)"
	[ "$dry_run" -eq 1 ] || cp "$local_binary" "$tmp_dir/$NAME"
}

# stage_binary puts the new program next to its target. One that does not start here
# never replaces one that works.
stage_binary() {
	mkdir -p "$bin_dir"
	bin_dir=$(cd "$bin_dir" && pwd) # service definitions need an absolute path
	new_binary="$bin_dir/.$NAME.new"
	cp "$tmp_dir/$NAME" "$new_binary"
	chmod 0755 "$new_binary"
	new_version=$("$new_binary" version) ||
		die "the new $NAME does not start on this computer (see the message above); nothing was replaced"
}

# place_binary installs atomically, by renaming. The same program again keeps its
# file, so that service_unchanged can tell.
place_binary() {
	if [ -x "$bin_dir/$NAME" ] && cmp -s "$new_binary" "$bin_dir/$NAME" 2>/dev/null; then
		rm -f "$new_binary"
	else
		mv -f "$new_binary" "$bin_dir/$NAME"
	fi
	say "installed $new_version"

	case ":${PATH}:" in
	*":$bin_dir:"*) ;;
	*)
		say "note: the shell does not look into $bin_dir yet, so it answers \"command not found\"."
		say "Logging out and in again often solves this. For this window, run:"
		say "  export PATH=\"$bin_dir:\$PATH\""
		;;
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

	stage_binary
	[ "$install_service" -eq 0 ] || protect_running_service
	place_binary
	if [ "$install_service" -eq 1 ]; then
		prepare_service_home
		prepare_server
	fi
	[ "$run_setup" -eq 0 ] || run_setup_command
	[ "$install_service" -eq 1 ] || return 0
	[ -z "$take_over" ] || take_over_queue
	install_helper
	protect_from_needrestart
	note_other_units
	if service_unchanged; then
		say "the running server already has this program, definition and keys; it goes on without a restart"
		return
	fi
	settle "The new program is in place, but the old server goes on until it is restarted. To finish, run the same command again"
	say "starting the service; a running server restarts, which interrupts its current downloads and recordings"
	refresh_backup
	install_unix_service
}

# sed_replacement escapes text used on the replacement side of a sed command.
sed_replacement() {
	printf '%s' "$1" | sed 's/[\\&|]/\\&/g'
}

# shell_quote returns one single-quoted POSIX shell word.
shell_quote() {
	printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\"'\"'/g")"
}

# fill_template prints one shipped service template with the actual binary and
# home paths. YT2Aorg is never evaluated by a shell.
fill_template() {
	binary_replacement=$(sed_replacement "$bin_dir/$NAME")
	home_replacement=$(sed_replacement "$2")
	sed \
		-e "s|__BINARY__|$binary_replacement|g" \
		-e "s|__HOME__|$home_replacement|g" \
		"$1"
}

# render_service TEMPLATE DESTINATION HOME MODE installs a filled template.
render_service() {
	fill_template "$1" "$3" >"$2.new"
	chmod "$4" "$2.new"
	mv -f "$2.new" "$2"
}

has_systemd() {
	[ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1
}

# find_definition sets the template and the place of the service definition,
# and the home that is written into it.
find_definition() {
	definition_home="$service_home"
	case "$os" in
	linux)
		template=systemd/yt2aorg.service definition=/etc/systemd/system/yt2aorg.service
		has_systemd || template=openrc/yt2aorg definition=/etc/init.d/yt2aorg
		;;
	freebsd) template=freebsd/yt2aorg definition=/usr/local/etc/rc.d/yt2aorg ;;
	darwin)
		template=launchd/org.yt2aorg.server.plist definition="$HOME/Library/LaunchAgents/org.yt2aorg.server.plist"
		definition_home="$HOME"
		;;
	esac
	template="$service_files/$template"
}

# server_runs looks at the server itself. OpenRC, daemon(8) and launchd call a
# service started while they wait to start its crashed server again.
server_runs() {
	if [ "$os" = linux ] && has_systemd; then
		systemctl is-active --quiet yt2aorg.service
		return
	fi
	pgrep -xf "$(printf '%s' "$bin_dir/$NAME" | sed 's/[][\.*^$+?(){}|]/\\&/g') serve" >/dev/null
}

# service_unchanged tells whether a restart would only interrupt a recording.
# The definition is written right before each start, so a program or keys newer
# than it are not loaded yet. The server starts yt-dlp and Deno anew for each
# video, but where they are it looks up only once. find -newer never opens a
# file that the service account could have planted.
service_unchanged() {
	find_definition
	[ "$first_tools" -eq 0 ] && [ -f "$definition" ] &&
		[ "$(fill_template "$template" "$definition_home")" = "$(cat "$definition")" ] &&
		[ -z "$(find "$bin_dir/$NAME" "$service_home/ia.ini" -newer "$definition" 2>/dev/null)" ] &&
		server_runs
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

find_service_home() {
	case "$os" in
	linux) service_home=/var/lib/yt2aorg ;;
	freebsd) service_home=/var/db/yt2aorg ;;
	darwin) service_home="${HOME:?HOME is not set}/Library/Application Support/yt2aorg" ;;
	esac
}

# prepare_service_home creates the service account and its private home. Root
# never changes files inside that home: the account could have planted links to
# system files there.
prepare_service_home() {
	find_service_home
	[ "$run_setup" -eq 0 ] || [ -e "$service_home/bin/yt-dlp" ] || first_tools=1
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

# watch_server fails when the server stops soon after its start. Service
# managers report success before that and start it again after 10 seconds, so
# three looks in a row tell a stopped server from one that starts slowly.
watch_server() {
	down=0
	for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
		sleep 1
		if server_runs; then down=0; else down=$((down + 1)); fi
		[ "$down" -lt 3 ] || return 1
	done
}

# report_service tells whether the installed service $1 works.
report_service() {
	[ "$os" = darwin ] || report_foreign_files
	say "watching the server for up to 15 seconds"
	if watch_server; then
		say "installed and started $1"
		[ "$setup_state" = unfinished ] || return 0
		say "its setup is not finished"
	elif checks=$(run_program check --lang en 2>&1); then
		say "the last messages of the server:"
		server_log || true
		[ -z "$state_saved" ] || [ "$os" != linux ] || say "to go back to the version before, run as root: ${helper##*/} --rollback"
		die "installed $1, but the server stops; find out why: $SERVICE_HELP"
	else
		say "installed $1, but its setup is not finished:"
		printf '%s\n' "$checks" | grep '^\[FAIL\]' || true
		say "until then the server stops and is started again every 10 seconds"
	fi
	print_service_setup
}

# server_log prints the last messages of the server, without control
# characters. OpenRC does not keep them.
server_log() {
	{
		case "$os" in
		linux) ! has_systemd || journalctl --unit yt2aorg.service --lines 8 --no-pager --output cat ;;
		freebsd) tail -n 8 /var/log/yt2aorg.log ;;
		darwin) tail -n 8 "$HOME/Library/Logs/yt2aorg.log" ;;
		esac
	} | LC_ALL=C tr -d '\000-\010\013-\037\177' | sed 's/^/  /'
}

# print_service_setup shows how to finish the setup of the service by hand.
print_service_setup() {
	[ "$os" = darwin ] && as=yourself || as=root
	say "finish its setup in a terminal with this command (as $as):"
	printf '  %s "%s"\n' "$(service_shell)" "$(service_command setup)"
}

install_linux_service() {
	if has_systemd; then
		mkdir -p /etc/systemd/system
		render_service "$template" "$definition" "$definition_home" 0644
		systemctl daemon-reload
		systemctl enable yt2aorg.service
		# "enable --now" would leave a running old version in place.
		systemctl restart yt2aorg.service
		report_service "systemd service yt2aorg.service"
		return
	fi
	mkdir -p /etc/init.d
	render_service "$template" "$definition" "$definition_home" 0755
	rc-update add yt2aorg default
	rc-service yt2aorg restart
	report_service "OpenRC service yt2aorg"
}

install_freebsd_service() {
	# Stop with the script that started the server; a newer one may track
	# another process.
	[ ! -x "$definition" ] || service yt2aorg onestop >/dev/null 2>&1 || true
	mkdir -p /usr/local/etc/rc.d /usr/local/etc/newsyslog.conf.d
	render_service "$template" "$definition" "$definition_home" 0755
	render_service "$service_files/freebsd/newsyslog.conf" \
		/usr/local/etc/newsyslog.conf.d/yt2aorg.conf "$service_home" 0644
	grep -qx 'yt2aorg_enable="YES"' /etc/rc.conf 2>/dev/null ||
		sysrc -f /etc/rc.conf yt2aorg_enable=YES >/dev/null
	service yt2aorg start
	report_service "FreeBSD service yt2aorg (log: /var/log/yt2aorg.log)"
}

install_macos_service() {
	agent="gui/$(id -u)/org.yt2aorg.server"
	mkdir -p "$HOME/Library/LaunchAgents" "$HOME/Library/Logs"
	chmod 0700 "$HOME/Library/LaunchAgents"
	touch "$HOME/Library/Logs/yt2aorg.log"
	chmod 0600 "$HOME/Library/Logs/yt2aorg.log"
	render_service "$template" "$definition" "$definition_home" 0600
	launchctl bootout "gui/$(id -u)" "$definition" >/dev/null 2>&1 || true
	# bootout returns before the old server has stopped, and bootstrap fails
	# until then.
	waited=0
	while launchctl print "$agent" >/dev/null 2>&1 && [ "$waited" -lt 30 ]; do
		sleep 1
		waited=$((waited + 1))
	done
	launchctl bootstrap "gui/$(id -u)" "$definition"
	report_service "launchd agent org.yt2aorg.server (log: ~/Library/Logs/yt2aorg.log)"
}

install_unix_service() {
	find_definition
	service_stopped=0 # from here on it is started in any case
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
		" $(shell_quote "${program:-$bin_dir/$NAME}") $*"
}

# run_program runs yt2aorg with the given plain arguments, for a service as its
# own account: root must not run tools from the service home.
run_program() {
	if [ "$install_service" -eq 0 ]; then
		"${program:-$bin_dir/$NAME}" "$@"
		return
	fi
	# shellcheck disable=SC2046 # the account switch is several words
	$(service_shell) "$(service_command "$@")"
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
		# prepare_server has asked for the keys already.
		[ "$keys_asked" -eq 0 ] || set -- --skip-keys
	else
		say "no terminal: running setup without questions (yt-dlp, Deno; no keys)"
		set -- --non-interactive --skip-keys
	fi
	setup_state=finished
	run_program setup "$@" || setup_state=unfinished
	[ "$setup_state" = finished ] || [ "$install_service" -eq 1 ] ||
		say "setup did not finish; the binary is installed. Run '$bin_dir/$NAME setup' again in a terminal to finish it"
}

# check_installation shows what the installed program, or the service with its
# own account, keys and tools, still lacks and how to finish its setup.
check_installation() {
	os=$(detect_os)
	bin_dir=$(cd "$bin_dir" && pwd) || die "$NAME is not installed in $bin_dir"
	if [ "$install_service" -eq 1 ]; then
		check_service_support
		find_service_home
	fi
	checked=0
	run_program check --lang en || checked=$?
	if [ "$checked" -eq 0 ]; then
		[ "$install_service" -eq 0 ] || server_runs ||
			die "everything is configured, but the server does not run; find out why: $SERVICE_HELP"
		return 0
	fi
	if [ "$install_service" -eq 1 ]; then
		print_service_setup
	else
		say "to finish the setup, run in a terminal: $bin_dir/$NAME setup"
	fi
	return "$checked"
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
	find_service_home
	[ "$os" != darwin ] && [ "$(id -u)" -ne 0 ] || settle "Nothing was removed. Run the same command again"
	case "$os" in
	linux)
		need_root_service Linux
		remove_marked "$needrestart_rule"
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
	[ ! -d "$service_home" ] || say "the queue, keys, settings and videos are still in $service_home"
	[ "$os" = darwin ] || [ ! -d "$backup_root" ] || say "backups made before updates are still in $backup_root"
	[ "$os" != linux ] || [ ! -e "$helper" ] || say "to delete all of that, too, run as root: ${helper##*/} --remove-everything"
}

# --- An update that loses nothing -------------------------------------------

interactive() { [ -t 0 ] && [ -t 1 ]; }

# ask QUESTION puts one line of the user into answer.
ask() {
	printf '%s' "$1"
	read -r answer || answer=""
}

# control_service start|stop acts on the installed service.
control_service() {
	case "$os" in
	linux) if has_systemd; then systemctl "$1" yt2aorg.service; else rc-service yt2aorg "$1"; fi ;;
	freebsd) service yt2aorg "$1" ;;
	darwin) return 0 ;; # install_macos_service does both
	esac
}

# care_available tells whether the program can look after a server. Versions before
# this script cannot.
care_available() { run_program server status --help >/dev/null 2>&1; }

# settle WHAT-NOW makes sure that a stop of the server cuts nothing off that the user
# wants to keep. The words say what is the case when it stops here.
settle() {
	server_runs || return 0
	if ! care_available; then
		say "this version of $NAME cannot tell whether an upload or a recording runs"
		return 0
	fi
	waiting=0
	while :; do
		busy=0
		state=$(run_program server status 2>&1) || busy=$?
		[ "$busy" -ne 0 ] || return 0
		[ "$waiting" -eq 1 ] || printf '%s\n' "$state"
		[ "$busy" -eq 3 ] || say "it is not known whether an upload or a recording runs (see above)"
		if [ -z "$busy_policy" ]; then
			interactive || die "stopped, so that nothing is cut off. $1 when it is quiet. Or add --wait, which waits for that moment, or --interrupt"
			ask "Wait until this has ended [w], cut it off now [c], or stop here [Enter]? "
			case "$answer" in
			[Ww]*) busy_policy="wait" ;;
			[Cc]*) busy_policy="interrupt" ;;
			*) die "stopped, because you did not want to cut anything off. $1 when it is quiet" ;;
			esac
		fi
		if [ "$busy_policy" = interrupt ]; then
			say "going on, as you wish"
			return 0
		fi
		[ "$busy" -eq 3 ] || die "waiting makes no sense while nobody can tell when it is quiet. $1 with --interrupt"
		[ "$waiting" -eq 1 ] || say "waiting for a quiet moment, and then going on by itself. The server works on meanwhile. Ctrl+C ends the waiting"
		waiting=1
		sleep 15
	done
}

# protect_running_service runs before anything of an installed service is replaced. It
# uses the new program: an old one cannot tell what it does, and the look changes nothing.
protect_running_service() {
	find_service_home
	[ -x "$bin_dir/$NAME" ] && [ -d "$service_home" ] || return 0
	! cmp -s "$new_binary" "$bin_dir/$NAME" || return 0
	program="$new_binary"
	settle "Nothing was changed. Run the same command again"
	save_state "nothing was replaced"
	program=""
}

# save_state WHAT-NOW keeps what is needed to go back: the program, the definition of the
# service, the settings and a checked copy of the job list. Only root can read it.
save_state() {
	[ "$os" != darwin ] || return 0
	if ! care_available; then
		say "note: this version of $NAME cannot make a backup of the job list, so there is none"
		return 0
	fi
	stamp=$(date -u +%Y%m%d-%H%M%S)
	backup="$backup_root/$stamp"
	serial=1
	while [ -e "$backup" ]; do backup="$backup_root/$stamp-$serial"; serial=$((serial + 1)); done
	mkdir -p "${backup_root%/*}"
	(umask 077 && mkdir -p "$backup_root" && mkdir "$backup") || die "cannot create the folder $backup; $1"
	if ! save_queue "$backup"; then
		rm -rf "$backup"
		die "the backup of the job list failed (see above); $1. Free some disk space, or repair the job list, then run the same command again"
	fi
	find_definition
	cp -p "$bin_dir/$NAME" "$backup/$NAME" || die "cannot save the program in $backup; $1. Free some disk space, then run the same command again"
	"$bin_dir/$NAME" version >"$backup/version" 2>/dev/null || rm -f "$backup/version"
	[ ! -f "$definition" ] || cp -p "$definition" "$backup/definition"
	# Root does not open files in a folder that belongs to the service.
	run_as_service 'cat config.yaml' >"$backup/config.yaml" 2>/dev/null || rm -f "$backup/config.yaml"
	state_saved="$backup"
	say "saved the job list, the program and the settings in $backup"
	list_backups | tail -n +4 | while read -r old; do rm -rf "${backup_root:?}/$old"; done
}

list_backups() {
	# The names are dates, which ls prints as they are.
	# shellcheck disable=SC2010
	ls -1 "$backup_root" 2>/dev/null | grep -E '^[0-9]{8}-[0-9]{6}(-[0-9]+)?$' | sort -r || true
}

# save_queue DIR writes a copy of the job list there, and compares it with the checksum
# that the program has printed for it. A server without jobs has nothing to save.
save_queue() (
	umask 077
	run_program server backup - >"$1/jobs.sqlite.new" 2>"$1/format.new" || {
		cat "$1/format.new" >&2
		return 1
	}
	if grep -qx 'format 0' "$1/format.new"; then
		rm -f "$1/jobs.sqlite.new"
	else
		[ "$(sed -n 's/^sha256 //p' "$1/format.new")" = "$(sha256 "$1/jobs.sqlite.new")" ] || {
			echo "the copy does not match its checksum" >&2
			return 1
		}
		mv -f "$1/jobs.sqlite.new" "$1/jobs.sqlite" || return 1
	fi
	mv -f "$1/format.new" "$1/format"
)

# refresh_backup stops the server and saves the last changes of its job list, too.
refresh_backup() {
	[ -n "$state_saved" ] && [ -f "$state_saved/jobs.sqlite" ] || return 0
	server_runs || return 0
	service_stopped=1
	control_service stop || return 0
	save_queue "$state_saved" || say "note: the backup in $state_saved does not hold the changes of the last minutes"
}

# run_as_service runs one shell command line in the home of the service, as its account.
run_as_service() {
	# shellcheck disable=SC2046 # the account switch is several words
	$(service_shell) "cd $(shell_quote "$service_home") && $1"
}

# prepare_server writes careful settings for a new server, and asks for the keys and the
# Telegram bot in fields that do not show them. A later run only asks for what is missing.
prepare_server() {
	run_program server init --help >/dev/null 2>&1 || return 0
	if [ "$run_setup" -eq 1 ] && interactive; then
		keys_asked=1
		run_program server init || say "not everything was stored (see above); the installation goes on"
	else
		run_program server init --non-interactive || say "the settings for a new server were not written (see above); the installation goes on"
	fi
}

# install_helper keeps this script on the server, so that logs, a way back and a removal
# need no download.
install_helper() {
	[ "$os" != darwin ] || return 0
	grep -q "$owner_mark" "$0" 2>/dev/null || return 0
	mkdir -p "${helper%/*}"
	cp "$0" "$helper.new"
	chmod 0755 "$helper.new"
	mv -f "$helper.new" "$helper"
}

# protect_from_needrestart keeps updates of the system from restarting the server in the
# middle of an upload. needrestart is there on every Ubuntu server.
protect_from_needrestart() {
	[ "$os" = linux ] && [ -d "$needrestart_dir" ] || return 0
	if [ -e "$needrestart_rule" ] && ! has_mark "$needrestart_rule"; then
		say "note: $needrestart_rule was not written by this installer, so it stays as it is"
		return 0
	fi
	cat >"$needrestart_rule.new" <<EOF
# $owner_mark.
# A restart in the middle of an upload or a recording would cut it off. Updates of the
# system leave the server alone; it uses them after its next start.
\$nrconf{override_rc}->{qr(^yt2aorg\\.service\$)} = 0;
EOF
	chmod 0644 "$needrestart_rule.new"
	mv -f "$needrestart_rule.new" "$needrestart_rule"
}

# note_other_units warns about servers that somebody set up by hand. Two of them with
# the same jobs would send the same uploads.
note_other_units() {
	[ "$os" = linux ] || return 0
	others=$(other_units)
	[ -n "$others" ] || return 0
	say "note: these services were not set up by this installer, and stay as they are:"
	printf '%s\n' "$others" | sed 's/^/  /'
	say "If they belong to an old YT2Aorg, switch them off. An enabled one starts again with the computer:"
	say "  systemctl disable --now NAME"
}

other_units() {
	for unit in /etc/systemd/system/yt2aorg-*.service /run/systemd/transient/yt2aorg*.service; do
		[ ! -e "$unit" ] || printf '%s\n' "${unit##*/}"
	done
}

# --- The queue of an old server ---------------------------------------------

# find_old_queue finds the job list before anything is changed.
find_old_queue() {
	for old_queue in "$take_over/jobs.sqlite" "$take_over/.local/share/yt2aorg/jobs.sqlite" "$take_over"; do
		[ ! -f "$old_queue" ] || break
	done
	[ -f "$old_queue" ] ||
		die "there is no job list in $take_over; nothing was changed. Name the folder that holds jobs.sqlite, or a backup of it (jobs.sqlite, .tar or .tar.gz)"
	old_queue=$(cd "$(dirname "$old_queue")" && pwd)/$(basename "$old_queue")
	user=$(queue_user "$old_queue")
	[ -z "$user" ] ||
		die "the old server still uses $old_queue (process $user); nothing was changed. Stop it for good when no upload runs, then run the same command again"
}

# queue_user prints a process that has the file open.
queue_user() {
	[ -d /proc/self/fd ] || return 0
	name=$(printf '%s' "$1" | sed 's/[][*?\\]/\\&/g')
	{ find /proc/[0-9]*/fd -lname "$name" 2>/dev/null || true; } | sed -n 's|.*/\([0-9][0-9]*\)/fd/.*|\1|p' | head -n 1
}

# take_over_queue gives the old job list to the program. Root reads it, because the
# account of the service may not; the program sees only this copy.
take_over_queue() {
	care_available || die "this version of $NAME cannot take over a job list, so the service was not started. Install a newer one"
	say "taking over the jobs and channels of $old_queue"
	if [ "$(head -c 15 "$old_queue" | LC_ALL=C tr -d '\000')" = "SQLite format 3" ]; then
		mkdir "$tmp_dir/queue"
		cp "$old_queue" "$tmp_dir/queue/jobs.sqlite"
		[ ! -f "$old_queue-wal" ] || cp "$old_queue-wal" "$tmp_dir/queue/jobs.sqlite-wal"
		tar -C "$tmp_dir/queue" -cf "$tmp_dir/queue.tar" .
		run_program server take-over - <"$tmp_dir/queue.tar" || take_over_failed
	else
		run_program server take-over - <"$old_queue" || take_over_failed
	fi
}

take_over_failed() {
	die "the old job list was not taken over (see above). The program is installed, and the old folder was not changed. Run the same command again when this is solved"
}

# --- An installed service ---------------------------------------------------

# installed_bin_dir prints where the program of the service is.
installed_bin_dir() {
	for file in /etc/systemd/system/yt2aorg.service /etc/init.d/yt2aorg; do
		[ ! -f "$file" ] || sed -n "s|^ExecStart=\(/.*\)/$NAME serve\$|\1|p; s|^command=\"\(/.*\)/$NAME\"\$|\1|p" "$file"
	done | head -n 1
}

care_for_service() {
	os=$(detect_os)
	[ "$os" = linux ] || die "this works only for the service on Linux; for other systems see $SERVICE_HELP"
	[ "$(id -u)" -eq 0 ] || die "this needs root: put sudo in front of the same command"
	find_service_home
	find_definition
	case "$care" in
	logs) make_support_bundle ;;
	rollback) rollback ;;
	remove) remove_everything ;;
	esac
}

# make_support_bundle collects as root what only root can read. The program cleans it with
# the account of the service, and searches the result for the real keys. Nothing that this
# function collects is ever given out itself.
make_support_bundle() {
	[ -d "$service_home" ] || die "there is no service of $NAME here: $service_home does not exist"
	care_available || die "$bin_dir/$NAME is missing, does not start or is too old, and only it can remove the keys from the logs. Install it again, or go back with --rollback, then repeat this"
	if [ "$dry_run" -eq 1 ]; then
		say "dry run: would collect the log of the last 14 days, versions, settings and counts, without keys, logins and names"
		return
	fi
	output=${output:-$PWD/yt2aorg-support-$(date +%Y%m%d-%H%M%S).tar.gz}
	[ ! -e "$output" ] || die "$output exists already; choose another name with --output FILE"
	say "collecting the log of the last 14 days, versions, settings and counts"
	rm -rf "$tmp_dir/parts"
	mkdir "$tmp_dir/parts"
	collect_parts "$tmp_dir/parts"
	tar -C "$tmp_dir/parts" -cf "$tmp_dir/parts.tar" .
	run_program server support --parts - --output - <"$tmp_dir/parts.tar" >"$tmp_dir/bundle" ||
		die "no file was made, so nothing private can get out (the reason is above)"
	(umask 077 && set -C && cat "$tmp_dir/bundle" >"$output") || die "cannot write $output; choose another place with --output FILE"
	# Whoever used sudo has to fetch the file as himself.
	[ -z "${SUDO_UID:-}" ] || chown "$SUDO_UID" "$output" || true
	say "made $output"
	say "Keys, tokens, cookies, logins, links and names were removed; its README.txt says what was left out. Look into it before you send it."
}

collect_parts() {
	if has_systemd; then
		journalctl --unit yt2aorg.service --since "14 days ago" --no-hostname --output short-iso --no-pager >"$1/journal.log" 2>/dev/null || true
		systemctl cat yt2aorg.service >"$1/unit.txt" 2>/dev/null || true
		systemctl show yt2aorg.service --property ActiveState,SubState,Result,UnitFileState,ExecMainStatus,NRestarts \
			--property ActiveEnterTimestamp,MemoryCurrent,MemoryPeak,MemorySwapPeak,CPUUsageNSec >"$1/service.txt" 2>/dev/null || true
	fi
	{
		echo "other services named yt2aorg: $(other_units | wc -l)"
		if [ -e "$needrestart_rule" ]; then echo "needrestart: has a rule"; else echo "needrestart: no rule"; fi
		echo "backups: $(list_backups | wc -l)"
	} >>"$1/service.txt"
	{
		sed -n 's/^PRETTY_NAME=//p' /etc/os-release
		uname -srm
		uptime
		grep -E '^(MemTotal|MemAvailable|SwapTotal|SwapFree):' /proc/meminfo
		echo "disk of $service_home, MB (size, used, free):"
		df -Pk "$service_home" | awk 'NR == 2 { print int($2 / 1024), int($3 / 1024), int($4 / 1024) }'
		echo "size of the data, MB: $(du -sk "$service_home" | awk '{ print int($1 / 1024) }')"
	} >"$1/system.txt" 2>/dev/null || true
	# These names are looked for in the texts and removed. They are not packed.
	printf '%s\n' "$(uname -n)" "${SUDO_USER:-}" >"$1/private.txt"
}

# rollback goes back to the state before the last update.
rollback() {
	target=""
	for saved in $(list_backups); do
		[ -f "$backup_root/$saved/$NAME" ] || continue
		cmp -s "$backup_root/$saved/$NAME" "$bin_dir/$NAME" || { target="$backup_root/$saved" && break; }
	done
	[ -n "$target" ] || die "there is no backup of another version in $backup_root. The installer makes one before each update of the service"
	new_binary="$bin_dir/.$NAME.new"
	cp "$target/$NAME" "$new_binary"
	chmod 0755 "$new_binary"
	# One of the two can do this work. Very old versions cannot.
	care_available || program="$new_binary"
	care_available || die "neither the installed program nor the saved one can do this. By hand: stop the service, copy $target/$NAME to $bin_dir, and start the service"
	say "going back to $(cat "$target/version" 2>/dev/null || echo "an earlier version"), saved in ${target##*/}"
	if [ "$dry_run" -eq 1 ]; then
		say "dry run: nothing was changed"
		return
	fi
	settle "Nothing was changed. Run the same command again"
	save_queue "$tmp_dir" || die "the job list cannot be read (see above); nothing was changed"
	forgets=0
	if [ -f "$target/jobs.sqlite" ] && ! grep -qx "$(sed -n '/^format /p' "$tmp_dir/format")" "$target/format"; then
		confirm_forgetting
		forgets=1
	fi
	save_state "nothing was changed"
	if [ "$forgets" -eq 0 ]; then
		say "both versions read the same job list, so it stays as it is"
		service_stopped=1
		control_service stop
	else
		service_stopped=1
		control_service stop
		run_program server restore - <"$target/jobs.sqlite" || die "the old job list was not put back (see above), so the newer version goes on"
	fi
	mv -f "$new_binary" "$bin_dir/$NAME"
	program=""
	[ ! -f "$target/definition" ] || cp "$target/definition" "$definition"
	! has_systemd || systemctl daemon-reload
	service_stopped=0
	control_service start
	say "the state before this is saved in $state_saved; --rollback again returns to it"
	[ ! -f "$target/config.yaml" ] || say "config.yaml was not changed. If the old version refuses it, the settings from then are in $target/config.yaml"
	report_service "the earlier version"
}

confirm_forgetting() {
	say "the earlier version cannot read the job list of today. It gets the one from ${target##*/} back, and forgets everything since then:"
	say "jobs, channels and logins that were added, and uploads that archive.org has refused meanwhile. It could send those again."
	[ "$forget_newer" -eq 0 ] || return 0
	interactive || die "nothing was changed. To accept this, add --forget-newer-jobs"
	ask "Type FORGET to accept this: "
	[ "$answer" = FORGET ] || die "nothing was changed"
}

# --- Complete removal -------------------------------------------------------

# has_mark FILE tells whether this script has written the file.
has_mark() { [ -f "$1" ] && [ ! -L "$1" ] && grep -q "$owner_mark" "$1"; }

remove_marked() { ! has_mark "$1" || rm -f "$1"; }

# find_removal fills going, one path in each line, and staying, with the reasons. Only
# what an installation creates is on the first list. A link is never followed.
find_removal() {
	going="" staying="" account=0
	if [ -f "$definition" ] && [ ! -L "$definition" ] && grep -q "YT2AORG_HOME=.*$service_home" "$definition"; then
		goes "$definition"
	elif [ -e "$definition" ] || [ -L "$definition" ]; then
		stays "$definition" "it is not the service of this installer"
	fi
	goes_program "$bin_dir/$NAME"
	for file in "$needrestart_rule" "$helper"; do
		if has_mark "$file"; then goes "$file"; elif [ -e "$file" ]; then stays "$file" "this installer did not write it"; fi
	done
	goes_folder "$service_home"
	goes_folder "$backup_root"
	if [ "$(getent passwd yt2aorg | cut -d: -f6)" = "$service_home" ]; then
		account=1
	elif id yt2aorg >/dev/null 2>&1; then
		stays "the user yt2aorg" "its home is not $service_home"
	fi
	find_strangers
}

# find_strangers names what looks like a part of YT2Aorg, but was made by somebody else.
find_strangers() {
	[ ! -d "$definition.d" ] || stays "$definition.d" "somebody has written these settings by hand"
	elsewhere=""
	[ "$account" -eq 0 ] ||
		elsewhere=$(run_as_service "sed -n 's/^work_dir: *//p' config.yaml" 2>/dev/null | LC_ALL=C tr -cd '\n -~' | head -n 1) || elsewhere=""
	case "$elsewhere" in
	"" | "$service_home"/*) ;;
	*) stays "$elsewhere" "it is the work_dir of config.yaml, outside of $service_home, and may hold videos" ;;
	esac
	for file in $(other_units); do stays "the service $file" "this installer did not set it up"; done
	for file in .local/share/yt2aorg .config/yt2aorg .cache/yt2aorg .config/internetarchive; do
		[ ! -e "${HOME:-/root}/$file" ] || stays "${HOME:-/root}/$file" "it belongs to your own account, and other programs may use it"
	done
}

goes() {
	going="$going$1
"
}

stays() {
	staying="$staying  $1: $2
"
}

goes_program() {
	if [ -L "$1" ]; then
		stays "$1" "it is a link"
	elif [ -f "$1" ]; then
		case "$("$1" version 2>/dev/null):$going" in
		"$NAME "* | *"$definition"*) goes "$1" ;;
		*) stays "$1" "it does not say that it is $NAME" ;;
		esac
	fi
}

goes_folder() {
	if [ -L "$1" ]; then
		stays "$1" "it is a link to another place"
	elif [ -d "$1" ]; then
		goes "$1"
	fi
}

remove_everything() {
	find_removal
	if [ -z "$going" ] && [ "$account" -eq 0 ]; then
		say "there is nothing of an installed service here, so nothing is deleted"
		[ -z "$staying" ] || printf 'Not from this installer:\n%s' "$staying"
		return 0
	fi
	inside=$(awk -v home="$service_home" '$2 == home || index($2, home "/") == 1 { print $2 }' /proc/mounts)
	[ -z "$inside" ] || die "another disk or folder is mounted at $inside, and its files must not be deleted by accident. Nothing was deleted. Unmount it with umount, then run the same command again"
	show_removal
	if [ "$dry_run" -eq 1 ]; then
		say "dry run: nothing was deleted"
		return 0
	fi
	confirm_removal
	delete_everything
}

show_removal() {
	say "This deletes exactly the following, for good:"
	printf '%s' "$going" | while read -r file; do
		if [ -d "$file" ]; then
			echo "  $file, $(du -sh "$file" 2>/dev/null | awk '{ print $1 }'), with everything in it"
		else
			echo "  $file"
		fi
	done
	[ "$account" -eq 0 ] || echo "  the system user and group yt2aorg"
	say "In $service_home are the queue, the archive.org keys, the Telegram token, logins, settings and videos."
	[ -z "$staying" ] || {
		say "This stays:"
		printf '%s' "$staying"
	}
	say "ffmpeg and other packages stay, too, and so do items on archive.org and old lines in the log of the system."
	say "What is lost with the data:"
	if [ ! -d "$service_home" ] || [ -L "$service_home" ]; then
		echo "  nothing, there is no data"
	elif [ "$account" -eq 1 ] && care_available; then
		run_program server status || true
	else
		echo "  This cannot be told, because $bin_dir/$NAME is missing or too old."
		echo "  Look into $service_home/work yourself: videos there may not be on archive.org."
	fi
}

confirm_removal() {
	[ "$delete_confirmed" -eq 0 ] || return 0
	interactive || die "nothing was deleted: there is no terminal to ask you on. To accept the list above, add --yes-delete-everything. To keep the logs, run --logs first"
	if [ "$account" -eq 1 ] && care_available; then
		ask "Make a file with the logs for the developers first, without keys and names? [Y/n] "
		case "$answer" in
		[Nn]*) ;;
		*)
			if ! (
				trap - EXIT # tmp_dir is still needed
				make_support_bundle
			); then
				ask "There is no such file (see above). Go on without it? [y/N] "
				case "$answer" in [Yy]*) ;; *) die "nothing was deleted" ;; esac
			fi
			;;
		esac
	fi
	ask "To delete everything on the list, type DELETE: "
	[ "$answer" = DELETE ] || die "nothing was deleted"
}

delete_everything() {
	case "$going" in
	*"$definition"*)
		if has_systemd; then
			systemctl disable --now yt2aorg.service || die "the service does not stop, so nothing was deleted. See: systemctl status yt2aorg"
		else
			rc-service yt2aorg stop || true
			rc-update del yt2aorg default >/dev/null 2>&1 || true
		fi
		;;
	esac
	if [ "$account" -eq 1 ] && pgrep -u yt2aorg >/dev/null 2>&1; then
		die "programs of the user yt2aorg still run (ps -u yt2aorg). Nothing was deleted, but the service was switched off. End them, then run the same command again"
	fi
	failed=""
	while read -r file; do
		[ -n "$file" ] || continue
		# rm deletes a link itself, and never what it leads to.
		rm -rf "$file" || true
		if [ -e "$file" ] || [ -L "$file" ]; then failed="$failed $file"; else say "deleted $file"; fi
	done <<EOF
$going
EOF
	! has_systemd || systemctl daemon-reload
	[ "$account" -eq 0 ] || delete_account || failed="$failed user:yt2aorg"
	[ -z "$failed" ] || die "this could not be deleted:$failed. The reason is above; run the same command again when it is solved"
	say "YT2Aorg is gone from this server"
}

delete_account() {
	if command -v userdel >/dev/null 2>&1; then userdel yt2aorg; else deluser yt2aorg; fi || return 1
	# This usually removes the group, too.
	! getent group yt2aorg >/dev/null 2>&1 || groupdel yt2aorg 2>/dev/null || delgroup yt2aorg || return 1
	say "deleted the user and group yt2aorg"
}

main() {
	parse_args "$@"
	[ -z "$care" ] || [ -n "$bin_dir" ] || bin_dir=$(installed_bin_dir)
	[ -n "$bin_dir" ] || bin_dir=$(default_bin_dir)
	if [ "$check" -eq 1 ]; then
		check_installation
		return
	fi
	[ -z "$take_over" ] || find_old_queue
	tmp_dir=$(mktemp -d 2>/dev/null || mktemp -d -t yt2aorg)
	if [ -n "$care" ]; then
		care_for_service
	elif [ "$uninstall" -eq 1 ]; then
		[ "$install_service" -eq 0 ] || uninstall_unix_service
		uninstall_binary
	else
		install_yt2aorg
	fi
}

main "$@"
