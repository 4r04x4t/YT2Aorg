//go:build !windows

package wire

import (
	"strings"
	"testing"
)

// A new FreeBSD refuses to fetch pkg itself unless ASSUME_ALWAYS_YES is set.
const logCall = `echo "${0##*/} $*${ASSUME_ALWAYS_YES:+ $ASSUME_ALWAYS_YES}" >>"$BOX/calls"`

func TestGetInstallsOnlyMissingPackages(t *testing.T) {
	t.Parallel()

	const apt = "apt-get install -y --no-install-recommends --no-upgrade --no-remove "
	for name, test := range map[string]struct {
		system, manager string
		missing         []string
		want            string
	}{
		"nothing":  {manager: "apt-get"},
		"apt":      {manager: "apt-get", missing: []string{"ffmpeg"}, want: "apt-get update\n" + apt + "ffmpeg\n"},
		"dnf":      {manager: "dnf", missing: []string{"ffmpeg"}, want: "dnf install -y ffmpeg-free\n"},
		"apk":      {manager: "apk", missing: []string{"ffmpeg"}, want: "apk add --no-cache ffmpeg\napk add --no-cache deno\n"},
		"pacman":   {manager: "pacman", missing: []string{"ffmpeg"}, want: "pacman -S --noconfirm --needed ffmpeg\n"},
		"zypper":   {manager: "zypper", missing: []string{"ffmpeg"}, want: "zypper --non-interactive install --no-recommends ffmpeg\n"},
		"FreeBSD":  {system: "FreeBSD", manager: "pkg", missing: []string{"ffmpeg"}, want: "pkg install -y ffmpeg yes\npkg install -y deno yes\npkg install -y python3 yes\n"},
		"Homebrew": {system: "Darwin", manager: "brew", missing: []string{"ffmpeg"}, want: "brew install ffmpeg\n"},
	} {
		box := newGetSandbox(t)
		if test.manager != "brew" { // Homebrew refuses to run as root
			box.stub("id", "echo 0")
		}
		if test.system != "" {
			box.stub("uname", `case "$1" in -m) echo x86_64 ;; *) echo `+test.system+` ;; esac`)
			box.stub("sysctl", "echo 8000000000")
		}
		box.stub(test.manager, logCall)
		for _, command := range test.missing {
			box.hide(command)
		}
		box.answers[getSource+"refs/heads/main"] = box.sourceArchive(getCommit, strings.Replace(fakeInstaller, "echo", ":", 1))
		box.stub("go", strings.Replace(fakeGo, `echo "go $*"`, `: "go $*"`, 1))
		out, code := box.run("--yes")
		if calls := box.calls(); code != 0 || calls != test.want {
			t.Errorf("%s: code=%d calls:\n%swant:\n%s\n%s", name, code, calls, test.want, out)
		}
	}
}

// Without certificates or a download program nothing can be fetched, so these
// come first and the question for a release waits for them.
func TestGetInstallsWhatItNeedsItselfFirst(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("id", "echo 0")
	box.stub("go", strings.Replace(fakeGo, `echo "go $*"`, `: "go $*"`, 1))
	for _, name := range []string{"etc/ssl/certs/ca.pem", "real/gzip"} {
		box.moveAway(name)
	}
	box.moveAway("real/curl")
	box.stub("apt-get", logCall+`
case "$*" in *install*curl*) mv "$BOX/away/curl" "$BOX/away/gzip" "$BOX/real/" ;; esac`)
	out, code := box.run("--yes", "--no-setup")
	if calls := box.calls(); code != 0 || !strings.HasSuffix(calls, " gzip curl ca-certificates\n") {
		t.Errorf("code=%d calls=%s\n%s", code, calls, out)
	}

	broken := newGetSandbox(t)
	broken.hide("gzip")
	broken.stub("id", "echo 0")
	broken.stub("apt-get", "echo 'E: Unable to locate package'; exit 100")
	if out, code := broken.run("--yes"); code != 1 || broken.installed() ||
		!strings.Contains(out, "Unable to locate package") || !strings.Contains(out, "these programs are missing: gzip") {
		t.Errorf("broken: code=%d\n%s", code, out)
	}
}

// New servers install updates at their first start, and apt-get does not wait
// for the lock of the package lists by itself.
func TestGetWaitsForAnotherPackageManager(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.hide("ffmpeg")
	box.stub("id", "echo 0")
	box.stub("go", fakeGo)
	box.stub("sleep", ":")
	box.stub("apt-get", logCall+`
if [ ! -e "$BOX/$1.free" ]; then
	: >"$BOX/$1.free"
	echo "E: Could not get lock /var/lib/apt/lists/lock. It is held by process 639 (apt-get)"
	exit 100
fi`)
	out, code := box.run("--yes", "--no-setup")
	calls := box.calls()
	if code != 0 || strings.Count(calls, "apt-get update") != 2 || strings.Count(calls, "apt-get install") != 2 || strings.Contains(out, "ffmpeg is not installed") {
		t.Errorf("code=%d calls=%s\n%s", code, calls, out)
	}

	// The lock is never free: 10 minutes in all, not for each command.
	box.hide("ffmpeg")
	box.stub("sleep", logCall)
	box.stub("apt-get", "echo 'E: Could not get lock'; exit 100")
	out, code = box.run("--yes", "--no-setup")
	if calls := box.calls(); code != 0 || strings.Count(calls, "sleep 10\n") != 60 || !strings.Contains(out, "ffmpeg is not installed") {
		t.Errorf("for ever: code=%d calls=%s\n%s", code, calls, out)
	}
}

func TestGetGoesOnWithoutFFmpegAndExplains(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		manager, sudo, release string
		want                   []string
	}{
		"no rights":        {manager: "apt-get", want: []string{"tell you how to install ffmpeg", "as an administrator:", "--no-remove ffmpeg"}},
		"password needed":  {manager: "apt-get", sudo: `[ "$1" = -n ] && echo "sudo: a password is required"; exit 1`, want: []string{"a password is required", "as an administrator:"}},
		"no manager":       {want: []string{"tell you how to install ffmpeg", "https://brew.sh): ffmpeg"}},
		"RHEL without it":  {manager: "dnf", sudo: "echo 'No match for argument: ffmpeg-free'; exit 1", release: "ID=\"almalinux\"\nID_LIKE=\"rhel centos fedora\"\n", want: []string{"No match", "EPEL", "dnf install epel-release && crb enable"}},
		"Arch, old lists":  {manager: "pacman", sudo: "echo 'error: 404'; exit 1", want: []string{"pacman -Syu"}},
		"Fedora, no error": {manager: "dnf", sudo: `shift; "$@"`, release: "ID=fedora\n", want: []string{"installing ffmpeg-free"}},
	} {
		box := newGetSandbox(t)
		box.hide("ffmpeg")
		box.stub("go", fakeGo)
		if test.manager != "" {
			box.stub(test.manager, logCall)
		}
		if test.sudo != "" {
			box.stub("sudo", test.sudo)
		}
		box.write("etc/os-release", test.release)
		out, code := box.run("--yes", "--no-setup")
		if code != 0 || !box.installed() {
			t.Errorf("%s: code=%d\n%s", name, code, out)
		}
		for i, want := range test.want {
			test.want[i] = strings.ReplaceAll(want, "https://", box.url)
		}
		assertInOrder(t, out, test.want...)
	}
}
