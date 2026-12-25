#!/bin/sh
# One-command installer for YT2Aorg on Linux, macOS and FreeBSD.
#
# It installs missing system packages, gets the program (the published release,
# or else a build from source with a temporary Go) and hands over to
# deploy/install.sh of the same source. It says what it will do and asks first.
# Documentation: docs/deploy/install-script.md
set -eu

REPO="4r04x4t/YT2Aorg"
NAME="yt2aorg"
SCRIPT_URL="https://raw.githubusercontent.com/$REPO/main/deploy/get.sh"
# Measured with Go 1.27 on one CPU: 0.9 GB of disk and 0.7 GB of memory.
BUILD_DISK_MB=1500
BUILD_MEMORY_MB=900

version="${YT2AORG_VERSION:-}" bin_dir="${YT2AORG_BIN_DIR:-}" ref="" source_dir=""
service=0 setup=1 assume_yes=0 dry_run=0 uninstall=0
# bundle: the folder with a release and its checksum. care and passed: what install.sh
# is asked to do for an installed service, and options that only it needs.
bundle="" care="" passed="" take_over=""
helper=/usr/local/sbin/yt2aorg-server
os="" arch="" work="" roomy=0 http_status="" manager="" root="" needed="" wanted="" step=0 tries=0
# options: the command line of the user, quoted. refusal, advice: why this account
# cannot manage the service, and what to do. unchanged: 1 when the installed
# program already is the wanted version.
options="" dir_option="" refusal="" advice="" service_there=0 before="" build_version="" commit="" unchanged=0 no_release=""

# Programs started from here must not see keys, and install.sh gets its version
# as an option.
env_keys="${IA_ACCESS_KEY_ID:+yes}"
unset IA_ACCESS_KEY_ID IA_SECRET_ACCESS_KEY YT2AORG_TELEGRAM_TOKEN YT2AORG_VERSION

say() { printf '%s\n' "$*"; }
title() { printf '\n==> %s\n' "$*"; }
item() { step=$((step + 1)) && printf '  %d. %s\n' "$step" "$*"; }
have() { command -v "$1" >/dev/null 2>&1; }
has_terminal() { (: </dev/tty) 2>/dev/null; }

# die prints what went wrong and what to do next.
die() {
	printf '\nerror: %s\nWhat to do: %s\n' "$1" "$2" >&2
	exit 1
}

usage() {
	cat <<EOF
Usage: curl -fsSL $SCRIPT_URL | sh -s -- [options]

  --service         install and start the background service (Linux, FreeBSD: with sudo)
  --yes             accept the plan and ask nothing, not even for your archive.org keys
  --dry-run         show the plan and change nothing
  --bin-dir DIR     where the program goes (default: /usr/local/bin as root, else ~/.local/bin)
  --no-setup        do not install yt-dlp and Deno and do not ask for keys
  --version vX.Y.Z  install this published release
  --ref REF         build this branch, tag or commit from source
  --source DIR      build the source tree in DIR
  --bundle DIR      install the release in DIR, without GitHub (its own get.sh needs no option)
  --take-over PATH  continue with the jobs of an old server: its data folder or a backup
  --wait            before a restart, wait for the end of an upload or a recording
  --interrupt       cut it off instead; without both, the installer asks
  --uninstall       remove the program and its service; your data stays
  --logs            service on Linux: make a file for developers, without keys and names
  --rollback        service on Linux: go back to the version before the last update
  --remove-everything  service on Linux: delete it with all its data; it asks first
EOF
}

# quote prints one word as a shell needs it.
quote() {
	case "$1" in
	"" | *[!A-Za-z0-9_./:=@%+-]*) printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")" ;;
	*) printf '%s' "$1" ;;
	esac
}

# command_line SUDO OPTIONS prints the command that runs this script.
command_line() { printf 'curl -fsSL %s | %ssh -s --%s' "$SCRIPT_URL" "$1" "$2"; }

need_value() { [ $# -ge 2 ] && [ -n "$2" ] || die "$1 needs a value" "see --help"; }

parse_args() {
	for word; do options="$options $(quote "$word")"; done
	while [ $# -gt 0 ]; do
		case "$1" in
		--version) need_value "$@" && version=$2 && shift ;;
		--ref) need_value "$@" && ref=$2 && shift ;;
		--source) need_value "$@" && source_dir=$2 && shift ;;
		--bin-dir) need_value "$@" && bin_dir=$2 && shift ;;
		--service) service=1 ;;
		--no-setup) setup=0 ;;
		--yes | -y) assume_yes=1 ;;
		--dry-run) dry_run=1 ;;
		--uninstall) uninstall=1 ;;
		--bundle) need_value "$@" && bundle=$2 && shift ;;
		--take-over) need_value "$@" && take_over=$2 && shift ;;
		--wait) passed="$passed $1" ;;
		--interrupt) passed="$passed $1" ;;
		--yes-delete-everything | --forget-newer-jobs) passed="$passed $1" ;;
		--logs) care=$1 ;;
		--rollback) care=$1 ;;
		--remove-everything) care=$1 ;;
		-h | --help) usage && exit 0 ;;
		*) die "unknown option: $1" "see --help" ;;
		esac
		shift
	done
	[ -n "$bundle$version$ref$source_dir" ] || find_own_bundle
	case "${version:+v}${ref:+r}${source_dir:+s}${bundle:+b}" in
	??*) die "--version, --ref, --source and --bundle exclude each other" "choose one of them" ;;
	esac
	[ -z "$bundle" ] || bundle=$(cd "$bundle" && pwd) || die "--bundle is not a directory" "see --help"
	[ -z "$take_over" ] || [ "$service" -eq 1 ] || die "--take-over is for the service" "add --service"
	[ -z "$take_over" ] || [ -e "$take_over" ] || die "$take_over does not exist" "name the data folder of the old server, or a backup of it"
	# Both become part of an address and of a file name.
	case "$version$ref" in
	-* | *..* | *[!A-Za-z0-9._/-]*) die "'$version$ref' is not a version, branch, tag or commit" "see --help" ;;
	esac
	case "$version" in latest) version="" ;; [0-9]*) version="v$version" ;; esac
	[ -z "$source_dir" ] || source_dir=$(cd "$source_dir" && pwd) || die "--source is not a directory" "see --help"
	[ "$(id -u)" -eq 0 ] && default_dir=/usr/local/bin || default_dir=${HOME:+$HOME/.local/bin}
	bin_dir=${bin_dir:-$default_dir}
	[ -n "$bin_dir" ] || die "HOME is not set, so there is no place for the program" "set HOME or add --bin-dir DIR"
	case "$bin_dir" in /*) ;; *) bin_dir="$PWD/$bin_dir" ;; esac
	[ "$bin_dir" = "$default_dir" ] || dir_option=" --bin-dir $(quote "$bin_dir")"
}

# find_own_bundle looks for a release next to this script. A server bundle is for a
# server, so root gets the service without asking for it.
find_own_bundle() {
	case "$0" in */get.sh | get.sh) ;; *) return 0 ;; esac
	own=$(cd "$(dirname "$0")" && pwd) || return 0
	[ -f "$own/checksums.txt" ] && ls "$own/${NAME}"_*.tar.gz >/dev/null 2>&1 || return 0
	bundle=$own
	[ "$(id -u)" -ne 0 ] || [ "$uninstall" -eq 1 ] || service=1
}

detect_system() {
	os=$(uname -s | tr '[:upper:]' '[:lower:]') arch=$(uname -m)
	case "$arch" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; esac
	case "$os-$arch" in linux-amd64 | linux-arm64 | darwin-amd64 | darwin-arm64 | freebsd-amd64 | freebsd-arm64) return ;; esac
	die "$(uname -s) on $(uname -m) is not supported" \
		"use Linux, macOS or FreeBSD on a 64-bit Intel, AMD or ARM computer; on Windows use deploy/install.ps1"
}

service_installed() {
	for file in /etc/systemd/system/yt2aorg.service /etc/init.d/yt2aorg /usr/local/etc/rc.d/yt2aorg \
		"${HOME:-}/Library/LaunchAgents/org.yt2aorg.server.plist"; do [ ! -e "$file" ] || return 0; done
	return 1
}

# check_service refuses now what install.sh would refuse only after the build.
check_service() {
	! service_installed || service_there=1
	case "$os:$(id -u)" in
	darwin:0)
		refusal="this account cannot manage the service: on macOS it runs as yourself"
		advice="leave out sudo: $(command_line "" "$options")"
		;;
	darwin:* | *:0) ;;
	*) refusal="this account cannot manage the service" advice="use sudo: $(command_line "sudo " "$options")" ;;
	esac
	if [ "$service" -eq 0 ] && [ -n "$refusal" ]; then return; fi
	# An installed service is updated or removed together with its program.
	# Otherwise it would go on with the old one, or restart a missing one forever.
	[ "$service_there" -eq 0 ] || service=1
	[ "$service_there" -eq 1 ] || [ "$uninstall" -eq 0 ] || service=0
	if [ "$os" = linux ] && [ "$service" -eq 1 ] && [ -z "$refusal" ] && [ ! -d /run/systemd/system ] && ! have rc-update; then
		refusal="this system has no systemd or OpenRC to run a service"
		advice="leave out --service and start '$NAME serve' yourself"
	fi
	[ -z "$refusal" ] || [ "$dry_run" -eq 1 ] || die "$refusal" "$advice"
}

# check_removal refuses an uninstall that would remove nothing.
check_removal() {
	[ "$service" -eq 0 ] && [ ! -e "$bin_dir/$NAME" ] || return 0
	[ "$service_there" -eq 0 ] || die "there is no $NAME in $bin_dir; the service was installed by an administrator" "$advice"
	found=$(command -v "$NAME") || found=DIR/$NAME
	die "there is no $NAME in $bin_dir" "name the directory that holds it: --bin-dir $(quote "${found%/*}")"
}

# other_service tells about a service that this account cannot update or remove.
other_service() {
	[ "$service_there" -eq 0 ] || [ "$service" -eq 1 ] || say "Note: the background service on this computer is not $1. For that, $advice"
}

cleanup() {
	[ -n "$work" ] && [ -d "$work" ] || return 0
	cd / && rm -rf "$work"
}

# make_work_dir makes a private directory on the first disk that has room for a
# build and lets programs run. /tmp is often a small disk in memory (tmpfs).
make_work_dir() {
	case "${TMPDIR:-/}" in /*) ;; *) TMPDIR="$PWD/$TMPDIR" ;; esac
	for base in "${TMPDIR:-}" /var/tmp "${HOME:-}" /tmp; do
		[ -n "$base" ] && [ -w "$base" ] || continue
		free=$(df -Pk "$base" 2>/dev/null | awk 'NR == 2 && $1 != "tmpfs" { print int($4 / 1024) }')
		[ "${free:-0}" -ge "$BUILD_DISK_MB" ] || continue
		work=$(mktemp -d "$base/yt2aorg-get.XXXXXX") || continue
		printf '#!/bin/sh\n' >"$work/try" && chmod 0700 "$work/try"
		"$work/try" 2>/dev/null && roomy=1 && return
		cleanup
	done
	work=$(mktemp -d "${TMPDIR:-/tmp}/yt2aorg-get.XXXXXX") || die "cannot create a temporary directory" "free some disk space"
}

check_build_resources() {
	[ "$roomy" -eq 1 ] || die "building needs $BUILD_DISK_MB MB of free disk space where programs may run" \
		"free some space, or name a directory on a larger disk with TMPDIR=/path"
	if [ "$os" = linux ]; then
		memory=$(awk '$1 == "MemAvailable:" || $1 == "SwapFree:" { mb += $2 / 1024 } END { print int(mb) }' /proc/meminfo)
	else
		memory=$(($(sysctl -n hw.memsize 2>/dev/null || sysctl -n hw.physmem) / 1048576))
	fi
	[ "$memory" -ge "$BUILD_MEMORY_MB" ] || die "building needs $BUILD_MEMORY_MB MB of free memory, and there are $memory MB" \
		"stop other programs or add swap space, then run the same command again"
}

# fetch URL FILE downloads one file. After a failure http_status holds the
# answer of the server, if there was one.
fetch() {
	if have curl; then
		http_status=$(curl -fsSL --proto '=https' --connect-timeout 20 --speed-limit 1000 --speed-time 60 \
			--retry 3 --retry-max-time 120 -w '%{http_code}' -o "$2" "$1" 2>"$work/fetch.log") && return
	else
		LC_ALL=C wget -T 60 -O "$2" "$1" 2>"$work/fetch.log" && return
		http_status=$(sed -nE 's/.*(ERROR|response|HTTP\/[0-9.]+) ([0-9]{3}).*/\2/p' "$work/fetch.log" | tail -n 1)
	fi
	return 1
}

# download_failed URL explains the last failure of fetch.
download_failed() {
	site=${1#https://} && site=${site%%/*} other=""
	case "$http_status" in
	403 | 429)
		[ "$site" != api.github.com ] || other=", or add --ref main, which builds from source without this question"
		die "$site refuses more requests from this address for now (rate limit)" "wait an hour and run the same command again$other"
		;;
	404) die "$1 does not exist" "check the name after --ref or --version" ;;
	esac
	tail -n 2 "$work/fetch.log" >&2
	die "the download from $site failed" "check the internet connection, DNS, the clock and proxy settings, then run the same command again"
}

# find_packages sorts missing packages into needed, without which this script
# cannot go on, and wanted, which YT2Aorg needs for its work.
find_packages() {
	managers="apt-get dnf apk pacman zypper pkg brew"
	[ "$os" != darwin ] || managers=brew
	for manager in $managers ""; do ! have "$manager" || break; done
	if [ -z "$manager" ]; then
		root=none
	elif [ "$manager" != brew ] && [ "$(id -u)" -ne 0 ]; then
		for root in sudo doas none; do ! have "$root" || break; done
		# Without a terminal, fail instead of asking nobody for a password.
		[ "$root" = none ] || has_terminal || root="$root -n"
	fi
	certificates=ca-certificates ffmpeg=ffmpeg
	[ "$manager" != pkg ] || certificates=ca_root_nss
	[ "$manager" != dnf ] || ffmpeg="ffmpeg-free"
	have tar || needed="$needed tar"
	have gzip || needed="$needed gzip"
	have curl || have wget || needed="$needed curl"
	[ "$os" = darwin ] || ls /etc/ssl/certs/* >/dev/null 2>&1 || needed="$needed $certificates"
	have ffmpeg || wanted="$wanted $ffmpeg"
	# yt-dlp needs Deno for YouTube. Deno has no official build for Alpine and
	# FreeBSD, and yt-dlp for FreeBSD is a Python program.
	case "$manager" in apk | pkg) have deno || wanted="$wanted deno" ;; esac
	[ "$manager" != pkg ] || have python3 || wanted="$wanted python3"
}

# install_line PACKAGE... prints the command that installs only what is missing.
# The same words are shown and run, so none of them may contain a space.
install_line() {
	case "$manager" in
	apt-get) line="env DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1 apt-get install -y --no-install-recommends --no-upgrade --no-remove" ;;
	dnf) line="dnf install -y" ;;
	apk) line="apk add --no-cache" ;;
	pacman) line="pacman -S --noconfirm --needed" ;;
	zypper) line="zypper --non-interactive install --no-recommends" ;;
	pkg) line="env ASSUME_ALWAYS_YES=yes pkg install -y" ;;
	brew) line="env HOMEBREW_NO_INSTALL_UPGRADE=1 HOMEBREW_NO_INSTALL_CLEANUP=1 HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK=1 brew install" ;;
	*) line="install with your system's package manager (macOS: https://brew.sh):" ;;
	esac
	# shellcheck disable=SC2048,SC2086 # drops extra spaces between the names
	echo $line $*
}

# run_manager runs a package manager quietly, with administrator rights. New
# servers install updates at their first start, so it waits for the lock, but
# not longer than 10 minutes in the whole run.
run_manager() {
	# shellcheck disable=SC2086 # root is empty or a command with its option
	while ! LC_ALL=C $root "$@" >"$work/packages.log" 2>&1 </dev/null; do
		if [ "$tries" -ge 60 ] || ! grep -Eqi 'get lock|unable to lock|locked by|advisory lock' "$work/packages.log"; then
			tail -n 12 "$work/packages.log" >&2
			return 1
		fi
		[ "$tries" -gt 0 ] || say "another program is installing packages; waiting for it (10 minutes at most)"
		tries=$((tries + 1))
		sleep 10
	done
}

# not_installed PACKAGE says how to add a package this script could not install.
not_installed() {
	say "$1 is not installed, and YT2Aorg needs it. Install it as an administrator:"
	say "  $(install_line "$1")"
	if [ "$manager" = pacman ]; then
		say "If a file was not found, update the whole system first: pacman -Syu"
	elif [ "$manager" = dnf ] && ! grep -Eq '^ID="?fedora' /etc/os-release 2>/dev/null; then
		say "RHEL, AlmaLinux and Rocky Linux do not ship ffmpeg, but their EPEL repository does. Enable it first:"
		say "  dnf install epel-release && crb enable    (RHEL: https://docs.fedoraproject.org/en-US/epel/)"
	fi
}

install_packages() {
	[ -n "$needed$wanted" ] || return 0
	title "Installing system packages"
	[ "$manager" != apt-get ] || [ "$root" = none ] || run_manager apt-get update || say "the package lists are not complete; trying anyway"
	[ -z "$needed" ] || say "installing$needed"
	# shellcheck disable=SC2046 # a command line of plain words
	[ -z "$needed" ] || { [ "$root" != none ] && run_manager $(install_line "$needed"); } ||
		die "these programs are missing:$needed" "as an administrator run: $(install_line "$needed")"
	for package in $wanted; do
		say "installing $package (this can take some minutes)"
		# shellcheck disable=SC2046 # a command line of plain words
		{ [ "$root" != none ] && run_manager $(install_line "$package"); } || not_installed "$package"
	done
}

# find_release sets version to the newest release, or ref to main without one.
find_release() {
	[ -z "$version$ref$source_dir$bundle" ] && [ "$uninstall" -eq 0 ] && [ -z "$care" ] || return 0
	latest="https://api.github.com/repos/$REPO/releases/latest"
	if fetch "$latest" "$work/latest.json"; then
		version=$(sed -n 's/.*"tag_name": *"\(v[0-9A-Za-z.-]*\)".*/\1/p' "$work/latest.json" | head -n 1)
		[ -n "$version" ] || die "GitHub's answer names no release" "add --ref main to build from source"
		return
	fi
	[ "$http_status" = 404 ] || download_failed "$latest"
	ref=main no_release=", because no release has been published yet"
}

# open_bundle checks and unpacks the release in the bundle. It holds the program, the
# service files and install.sh.
open_bundle() {
	archive=$(cd "$bundle" && ls "${NAME}"_*"_${os}_${arch}.tar.gz" 2>/dev/null) || archive=""
	case "$archive" in
	"") die "$bundle holds no program for $os/$arch" "make a bundle for this computer with: make server-bundle" ;;
	*[!A-Za-z0-9._+-]*) die "$bundle holds more than one program for $os/$arch, or one with an unusual name" "keep only the wanted one" ;;
	esac
	expected=$(awk -v f="$archive" '$2 == f || $2 == "*" f { print $1 }' "$bundle/checksums.txt" 2>/dev/null) || expected=""
	[ -n "$expected" ] || die "checksums.txt in $bundle does not name $archive" "copy the whole bundle again"
	[ "$(sha256 "$bundle/$archive")" = "$expected" ] || die "$archive does not match its SHA-256 checksum, so it was not used" "copy the bundle again"
	mkdir "$work/source"
	tar -xzof "$bundle/$archive" -C "$work/source" || die "$archive cannot be unpacked" "copy the bundle again"
	source_dir="$work/source"
	{ [ -f "$source_dir/$NAME" ] && grep -qs -e --check "$source_dir/deploy/install.sh"; } ||
		die "$archive holds no $NAME with its installer" "make the bundle with: make server-bundle"
	build_version=${archive#"${NAME}_"} && build_version=${build_version%"_${os}_${arch}.tar.gz"}
	[ ! -f "$bin_dir/$NAME" ] || ! cmp -s "$source_dir/$NAME" "$bin_dir/$NAME" || unchanged=1
}

# get_source puts the wanted tree into source_dir and names the version that a
# build from it gets, for example main-1a2b3c4.
get_source() {
	if [ -n "$bundle" ]; then
		open_bundle
		return
	fi
	name=${ref:-${version:-main}}
	if [ -n "$source_dir" ]; then
		name="local"
		[ ! -e "$source_dir/.git" ] || commit=$(git -C "$source_dir" rev-parse HEAD 2>/dev/null) || commit=""
	else
		say "downloading the source of $name"
		for path in "refs/heads/$name" "refs/tags/$name" "$name"; do
			address="https://codeload.github.com/$REPO/tar.gz/$path"
			! fetch "$address" "$work/source.tar.gz" || break
			[ "$http_status" = 404 ] && [ "$path" != "$name" ] || download_failed "$address"
		done
		# git archive writes the commit into the first header of the file.
		commit=$(gzip -dc "$work/source.tar.gz" 2>/dev/null | head -c 1024 | LC_ALL=C tr -c '0-9a-z=' '\n' |
			sed -n 's/^comment=\([0-9a-f]*\)$/\1/p' | head -n 1)
		mkdir "$work/source"
		tar -xzf "$work/source.tar.gz" -C "$work/source" || die "the source archive is damaged" "run the same command again"
		source_dir=$(echo "$work"/source/*)
	fi
	if [ ! -f "$source_dir/go.mod" ] || ! grep -qs -e --check "$source_dir/deploy/install.sh"; then
		die "$name is not a YT2Aorg source tree, or it is older than this script" \
			"choose a newer branch, tag or commit; --source needs the directory that holds go.mod and deploy/"
	fi
	commit=$(printf '%.7s' "$commit")
	build_version="$(echo "$name" | tr / -)${commit:+-$commit}"
	case "$before" in
	"$NAME local"*) ;; # its files may have changed since the commit
	"$NAME $build_version (commit ${commit:-?},"* | "$NAME ${version#v} ("*) unchanged=1 ;;
	esac
}

# find_program finds out what to install, before anything is changed.
find_program() {
	find_release
	get_source
	[ "$uninstall" -eq 1 ] || [ -n "$care$bundle$version" ] || [ "$unchanged" -eq 1 ] || check_build_resources
}

# version_at_least HAVE WANT compares Go versions; test versions never match.
version_at_least() {
	awk -v have="$1" -v want="$2" 'BEGIN {
		sub(/[ -]X:.*/, "", have) # experiments of a distribution
		if (have !~ /^[0-9]+[.][0-9.]+$/) exit 1
		split(have, h, "."); split(want, w, ".")
		for (i = 1; i <= 3; i++) if (h[i] + 0 != w[i] + 0) exit (h[i] + 0 < w[i] + 0)
	}'
}

# run_go keeps everything Go writes, even its settings, in the work directory.
run_go() {
	env HOME="$work/home" XDG_CONFIG_HOME="$work/home" GOENV=off GOWORK=off GOTOOLCHAIN=local GOFLAGS=-modcacherw \
		GOPATH="$work/gopath" GOMODCACHE="$work/gopath/mod" GOCACHE="$work/gocache" GOTMPDIR="$work" \
		CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "$go_command" "$@" </dev/null
}

find_go() {
	for go_command in "$(command -v go || true)" /usr/local/go/bin/go; do
		[ -x "$go_command" ] || continue
		installed=$(cd / && run_go env GOVERSION 2>/dev/null) || continue
		! version_at_least "${installed#go}" "$go_needed" || return 0
	done
	return 1
}

sha256() {
	if have sha256sum; then sha256sum "$1"; elif have shasum; then shasum -a 256 "$1"; else sha256 -r "$1"; fi | awk '{ print $1 }'
}

download_go() {
	fetch "https://go.dev/dl/?mode=json" "$work/go.json" || download_failed "https://go.dev/dl/?mode=json"
	# The list starts with the newest Go; the checksum follows the file name.
	entry=$(awk -F '"' -v RS=, -v end=".$os-$arch.tar.gz" '{ for (i = 2; i + 2 <= NF; i++) {
		if ($i == "filename") file = $(i + 2)
		if ($i == "sha256" && index(file, end)) { print file, $(i + 2); exit }
	} }' "$work/go.json")
	archive=${entry% *} expected=${entry#* }
	offered=${archive#go} && offered=${offered%".$os-$arch.tar.gz"}
	version_at_least "$offered" "$go_needed" || die "go.dev offers no Go $go_needed or newer for $os/$arch" \
		"install Go $go_needed yourself, then run the same command again"
	say "downloading Go $offered (70 MB)"
	fetch "https://go.dev/dl/$archive" "$work/go.tar.gz" || download_failed "https://go.dev/dl/$archive"
	[ "$(sha256 "$work/go.tar.gz")" = "$expected" ] ||
		die "the downloaded Go does not match its published SHA-256 checksum, so it was not used" \
			"run the same command again; if this repeats, something changes your downloads"
	tar -xzof "$work/go.tar.gz" -C "$work" || die "the Go archive cannot be unpacked" "check the free disk space"
	rm -f "$work/go.tar.gz"
	go_command="$work/go/bin/go"
}

# drop_go_settings forgets Go variables of the user that could change or break
# the build. Those that say where modules come from stay.
drop_go_settings() {
	for name in $(env | sed -n 's/^\(GO[A-Z0-9_]*\)=.*/\1/p'); do
		case "$name" in GOPROXY | GOSUMDB | GONOSUMDB | GONOPROXY | GOPRIVATE | GOINSECURE | GOAUTH) ;; *) unset "$name" ;; esac
	done
}

# build_program puts the program into the work directory. It keeps an installed
# build of the same commit, so repeating the command to update yt-dlp is quick.
build_program() {
	if [ "$unchanged" -eq 1 ]; then
		say "the installed program is already version $build_version"
		cp "$bin_dir/$NAME" "$work/$NAME"
		return
	fi
	if [ -n "$bundle" ]; then
		cp "$source_dir/$NAME" "$work/$NAME"
		return
	fi
	drop_go_settings
	go_needed=$(awk '$1 == "go" { print $2; exit }' "$source_dir/go.mod")
	find_go || download_go
	say "building version $build_version; on a small server this takes 5 to 15 minutes"
	info="github.com/$REPO/internal/buildinfo"
	flags="-s -w -X $info.version=$build_version -X $info.commit=${commit:-none} -X $info.date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	# Several compilers at once need more memory than small servers have.
	[ "$memory" -ge 3000 ] && jobs="" || jobs="-p=1"
	# shellcheck disable=SC2086 # jobs is empty or one word
	(cd "$source_dir" && run_go build $jobs -trimpath -buildvcs=false -ldflags "$flags" -o "$work/$NAME" "./cmd/$NAME") ||
		die "the build failed" "read the messages above; if the network or memory was the reason, run the same command again"
}

# run_installer hands over to install.sh. That asks for keys only when it reads
# from a terminal; the input of this script is the script itself.
run_installer() {
	set -- "$source_dir/deploy/install.sh" --bin-dir "$bin_dir" "$@"
	[ "$service" -eq 0 ] || set -- "$@" --service
	# shellcheck disable=SC2086 # options without spaces
	case " $* " in *" --check "*) ;; *) set -- "$@" $passed ;; esac
	if [ "$assume_yes" -eq 0 ] && has_terminal; then sh "$@" </dev/tty; else sh "$@" </dev/null; fi
}

# care_for_service hands over to install.sh, or to the copy of it that the service has.
# That asks its own questions.
care_for_service() {
	set -- "$care"
	[ -z "$dir_option" ] || set -- "$@" --bin-dir "$bin_dir"
	[ "$dry_run" -eq 0 ] || set -- "$@" --dry-run
	# shellcheck disable=SC2086 # options without spaces
	set -- "$@" $passed
	if [ -n "$bundle" ] || [ ! -f "$helper" ]; then
		find_packages
		[ -z "$needed" ] || die "these programs are missing:$needed" "as an administrator run: $(install_line "$needed")"
		get_source
		helper="$source_dir/deploy/install.sh"
	fi
	if has_terminal; then sh "$helper" "$@" </dev/tty; else sh "$helper" "$@" </dev/null; fi
}

plan_packages() {
	if [ -z "$needed$wanted" ]; then
		item "install no system packages: everything needed is there"
	elif [ "$root" = none ]; then
		item "tell you how to install$needed$wanted: that needs an administrator or a package manager"
	else
		item "install the missing system packages, without removing others:"
		[ "$manager" != apt-get ] || say "     ${root:+$root }apt-get update"
		say "     ${root:+$root }$(install_line "$needed$wanted")"
	fi
}

plan_program() {
	if [ -n "$bundle" ] && [ "$unchanged" -eq 0 ]; then
		item "take version ${build_version:-(unknown)} from $bundle and verify its checksum"
	elif [ -n "$version" ]; then
		item "download release $version from GitHub and verify its checksum"
	elif [ "$unchanged" -eq 1 ]; then
		item "keep the program $bin_dir/$NAME: it is already version $build_version"
		return
	elif [ -z "$ref$source_dir" ]; then
		item "download the newest release, or build it from source if there is none"
	else
		[ -z "$ref" ] && from=$source_dir || from="the source on GitHub ($ref)$no_release"
		item "build ${build_version:+version }${build_version:-the program} from $from"
		say "     with an installed Go, or else with a temporary, checksum-verified one from go.dev;"
		say "     this uses up to $BUILD_DISK_MB MB in $work and removes them afterwards"
	fi
	item "install the program as $bin_dir/$NAME${before:+, in place of $before}"
}

plan_service() {
	case "$service$service_there$unchanged" in
	0*) ;;
	10*) item "install and start the background service" ;;
	111) item "keep the background service; a running server restarts only if something else has changed, such as its keys" ;;
	*)
		[ "$os" = darwin ] || item "save the job list, the old program and the settings in /var/backups/yt2aorg"
		item "update and restart the background service; this interrupts its downloads and live recordings"
		case "$passed" in
		*--interrupt*) say "     without waiting for the end of an upload or a recording, as you wish" ;;
		*--wait*) say "     but it first waits for the end of an upload or a recording" ;;
		*) say "     but it stops and asks when an upload or a recording runs" ;;
		esac
		;;
	esac
	[ -z "$take_over" ] || item "take over the jobs and channels of $take_over, which stays as it is"
}

plan_removal() {
	[ "$service" -eq 0 ] || item "stop and remove the $NAME service"
	if [ -e "$bin_dir/$NAME" ]; then
		item "remove the program $bin_dir/$NAME"
	else
		say "Note: there is no program in $bin_dir. If you chose another directory, add --bin-dir DIR."
	fi
	other_service removed
	say "Your settings, keys, queue and downloads stay, and so do all system packages."
}

show_plan() {
	say "YT2Aorg installer for $os/$arch. This is what it will do:"
	[ "$dry_run" -eq 0 ] || [ "$service" -eq 0 ] || [ -z "$refusal" ] ||
		say "Note: without --dry-run it stops here: $refusal. To go on, $advice"
	if [ "$uninstall" -eq 1 ]; then
		plan_removal
		return
	fi
	plan_packages
	plan_program
	[ "$assume_yes" -eq 1 ] && keys="" || keys=", and ask for your archive.org keys"
	[ "$setup" -eq 0 ] || item "download yt-dlp and Deno (checksum-verified) for $NAME$keys"
	plan_service
	other_service updated
	say "Existing settings, keys, queue and downloads stay as they are."
}

confirm() {
	[ "$dry_run" -eq 0 ] || { say "Dry run: nothing was changed." || :; exit 0; }
	[ "$assume_yes" -eq 0 ] || return 0
	has_terminal || die "nothing was changed: there is no terminal to ask you on" \
		"to accept this plan, add --yes: $(command_line "" "$options --yes")"
	printf 'Continue? [Y/n] ' >/dev/tty
	read -r answer </dev/tty || answer=n
	case "$answer" in "" | [Yy] | [Yy][Ee][Ss]) ;; *) say "Nothing was changed." || :; exit 0 ;; esac
}

program_version() { "$bin_dir/$NAME" version 2>/dev/null || true; }

show_data() {
	home=${HOME:-/root}
	say "Your data was left in place. Delete it yourself if you no longer need it:"
	# The data of a service that stays is still in use.
	[ "$service" -lt "$service_there" ] || set -- /var/lib/yt2aorg /var/db/yt2aorg
	for path in "$@" "${YT2AORG_HOME:-}" "$home/.config/internetarchive/ia.ini" \
		"$home/Library/Application Support/yt2aorg" "$home/Library/Caches/yt2aorg" "${XDG_CONFIG_HOME:-$home/.config}/yt2aorg" \
		"${XDG_DATA_HOME:-$home/.local/share}/yt2aorg" "${XDG_CACHE_HOME:-$home/.cache}/yt2aorg"; do
		[ ! -e "$path" ] || say "  $path"
	done
}

# show_state shows what "yt2aorg check" says, for a service as its own account.
show_state() {
	if run_installer --check >"$work/check.log" 2>&1; then
		say "Ready:    everything it needs is installed and configured"
	elif grep -q '^\[FAIL\]' "$work/check.log"; then
		say "Missing:"
		# The failed checks with their hints, then the advice of install.sh. The
		# hint "yt2aorg setup" would set up this account instead of the service's.
		awk -v service="$service" '/^\[/ { show = /^\[FAIL\]/ } /^ *$/ { show = 0 } sub(/^yt2aorg-install: /, "") { show = 1 }
			show && !(service && /yt2aorg setup/) { print "  " $0 }' "$work/check.log"
		! grep -q '^\[FAIL\] Internet Archive keys' "$work/check.log" ||
			say "  You get archive.org keys at https://archive.org/account/s3.php"
		[ -z "$env_keys" ] || say "  The keys in your environment were not used here."
	else
		say "Problem:  the check of the installation failed:"
		tail -n 4 "$work/check.log" | sed 's/^/  /'
	fi
}

# show_commands shows how to start, open and look after the program.
show_commands() {
	run=$NAME
	[ "$(command -v "$NAME" || true)" = "$bin_dir/$NAME" ] || run=$(quote "$bin_dir/$NAME")
	case "$service$os" in
	0*)
		say "Try it:   $run archive --dry-run \"https://www.youtube.com/watch?v=WhWc3b3KhnY\""
		say "Server:   $run serve"
		;;
	1linux)
		say "Service:  systemctl status $NAME; its log: journalctl -u $NAME    (Alpine: rc-service $NAME status)"
		if [ -f "$helper" ]; then
			say "Trouble:  ${SUDO_USER:+sudo }${helper##*/} --logs makes a file for the developers, without your keys"
			say "Go back:  ${SUDO_USER:+sudo }${helper##*/} --rollback returns to the version before an update"
			say "Delete:   ${SUDO_USER:+sudo }${helper##*/} --remove-everything deletes the service with all its data"
		fi
		;;
	1freebsd) say "Service:  service $NAME status; its log: /var/log/$NAME.log" ;;
	1darwin) say "Service:  launchctl print gui/$(id -u)/org.yt2aorg.server; its log: ~/Library/Logs/$NAME.log" ;;
	esac
	[ "$service" -eq 0 ] || say "Use it:   https://github.com/$REPO/blob/main/docs/deploy/install-script.md#commands-for-the-service"
	! "$bin_dir/$NAME" web --help >/dev/null 2>&1 || say "Web:      ${SUDO_USER:+sudo }$run web login prints the link to the web interface while the server runs"
}

show_summary() {
	after=$(program_version)
	[ -n "$after" ] || die "$bin_dir/$NAME does not start" "choose another version with --version or --ref"
	title "YT2Aorg is installed"
	say "Program:  $bin_dir/$NAME"
	say "Version:  ${after#"$NAME "}"
	case "$before" in
	"") ;;
	"$after") say "Changed:  nothing, it was this version before" ;;
	*) say "Before:   ${before#"$NAME "}" ;;
	esac
	show_state
	show_commands
	other_service updated
	if [ -n "$bundle" ]; then
		say "Update:   run the same command with a newer bundle"
		say "Remove:   ${SUDO_USER:+sudo }sh $(quote "$bundle/get.sh")$dir_option --uninstall"
	else
		say "Update:   run the same command again"
		say "Remove:   $(command_line "${SUDO_USER:+sudo }" "$dir_option --uninstall")"
	fi
	say "Help:     https://github.com/$REPO/blob/main/docs/user/getting-started.md"
}

main() {
	parse_args "$@"
	detect_system
	check_service
	[ "$uninstall" -eq 0 ] || check_removal
	[ -z "$care" ] || service=1
	# A second Ctrl-C must not stop the clean-up, which takes a while.
	trap 'trap "" HUP INT TERM; cleanup' EXIT
	trap 'die "stopped" "run the same command again to start over"' HUP INT TERM
	# The reader of the output is gone, so a message here would fail again.
	trap 'exit 1' PIPE
	make_work_dir
	if [ -n "$care" ]; then
		care_for_service
		return
	fi
	before=$(program_version)
	[ "$uninstall" -eq 1 ] || find_packages
	# Without a needed program, such as curl, the plan stays general.
	if [ -z "$needed" ]; then
		say "Looking up the program. Nothing is installed or changed yet."
		find_program
	fi
	show_plan
	confirm # on its own line: after "&&" a failure above would skip it
	if [ "$uninstall" -eq 1 ]; then
		run_installer --uninstall || die "the removal did not finish" "read the messages above"
		show_data
		return
	fi
	install_packages
	[ -n "$build_version" ] || find_program
	title "Getting YT2Aorg"
	set -- --version "$version"
	if [ -z "$version" ]; then
		build_program
		set -- --binary "$work/$NAME"
	fi
	[ "$setup" -eq 1 ] || set -- "$@" --no-setup
	[ -z "$take_over" ] || set -- "$@" --take-over "$take_over"
	title "Installing YT2Aorg"
	run_installer "$@" || die "the installation did not finish" "read the messages above, then run the same command again"
	show_summary
}

# The braces make a shell that got only a part of this file run nothing.
{
	main "$@"
	exit
}
