//go:build !windows

package wire

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"
)

// newServiceSandbox is a sandbox where root installs a systemd service with
// the real install.sh. The service runs while the file "running" exists; a
// restart creates it, unless the file "crash" exists.
func newServiceSandbox(t *testing.T) *getSandbox {
	t.Helper()
	box := newGetSandbox(t)
	box.stub("id", "echo 0")
	box.stub("go", fakeGo)
	box.stub("sleep", ":")
	box.stub("systemctl", logCall+`
case "$1" in
restart) rm -f "$BOX/running"; [ -e "$BOX/crash" ] || : >"$BOX/running" ;;
is-active) [ -e "$BOX/running" ] ;;
esac`)
	box.stub("journalctl", `echo "the queue is newer than this program"`)
	box.stub("runuser", `[ "$1 $2 $3" = "-u yt2aorg --" ] && shift 3 && exec "$@"`)
	for _, name := range []string{"getent", "chown"} {
		box.stub(name, ":")
	}
	box.write("ready", "")
	return box
}

func (b *getSandbox) restarted() bool { return strings.Contains(b.calls(), "systemctl restart") }

func TestGetRestartsTheServerOnlyForAReason(t *testing.T) {
	t.Parallel()

	box := newServiceSandbox(t)
	out, code := box.run("--yes", "--service")
	if code != 0 || !box.restarted() {
		t.Fatalf("install: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "install and start the background service", "installed and started systemd service", "Ready:")

	// Updating yt-dlp must not cost the recording of a live stream.
	out, code = box.run("--yes")
	if code != 0 || box.restarted() {
		t.Errorf("same version: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "is already version main-1a2b3c4", "restarts only if", "goes on without a restart", "Ready:")

	later := time.Now().Add(time.Hour)
	for name, prepare := range map[string]func(){
		"it does not run":             func() { box.remove("running") },
		"new keys":                    func() { box.write("var/lib/yt2aorg/ia.ini", ""); box.touch("var/lib/yt2aorg/ia.ini", later) },
		"an update stopped half-way":  func() { box.touch("usr/local/bin/yt2aorg", later) },
		"the first yt-dlp of its own": func() { box.remove("var/lib/yt2aorg/bin/yt-dlp") },
		"another service definition":  func() { box.write("etc/systemd/system/yt2aorg.service", "[Unit]\n") },
	} {
		prepare()
		if out, code := box.run("--yes"); code != 0 || !box.restarted() {
			t.Errorf("%s: no restart, code=%d\n%s", name, code, out)
		}
		box.touch("usr/local/bin/yt2aorg", later.Add(-2*time.Hour))
		if err := os.RemoveAll(box.path("var/lib/yt2aorg/ia.ini")); err != nil {
			t.Fatal(err)
		}
	}

	box.answers[getSource+"refs/heads/main"] = box.sourceArchive(strings.Repeat("f", 40), box.setup)
	out, code = box.run("--yes")
	if code != 0 || !box.restarted() {
		t.Errorf("new version: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "restart the background service", "interrupts its downloads and live recordings", "Before:")
}

func TestGetUpdatesAndRemovesAReleaseWithItsService(t *testing.T) {
	t.Parallel()

	box := newServiceSandbox(t)
	box.offerRelease("v1.2.3")
	for _, restart := range []bool{true, false} {
		out, code := box.run("--yes", "--service", "--no-setup")
		if code != 0 || box.restarted() != restart {
			t.Errorf("restart wanted: %v, code=%d\n%s", restart, code, out)
		}
		assertInOrder(t, out, "download release v1.2.3", "checksum verified", "Version:  1.2.3 ", "Ready:")
	}
	box.offerRelease("v1.3.0")
	if out, code := box.run("--yes", "--no-setup"); code != 0 || !box.restarted() || !strings.Contains(out, "Before:   1.2.3 ") {
		t.Errorf("update: code=%d\n%s", code, out)
	}

	out, code := box.run("--yes", "--uninstall")
	if code != 0 || !strings.Contains(box.calls(), "systemctl disable --now yt2aorg.service") {
		t.Errorf("uninstall: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "stop and remove the yt2aorg service", "remove the program", "Your data was left in place", box.path("var/lib/yt2aorg"))
	for _, name := range []string{"usr/local/bin/yt2aorg", "etc/systemd/system/yt2aorg.service"} {
		if _, err := os.Stat(box.path(name)); err == nil {
			t.Errorf("%s is still there", name)
		}
	}

	// The service is there, but somebody has moved its program.
	box.write("etc/systemd/system/yt2aorg.service", "[Unit]\n")
	out, code = box.run("--yes", "--uninstall")
	if code != 0 || strings.Contains(out, "remove the program") || !strings.Contains(out, "add --bin-dir DIR") {
		t.Errorf("moved program: code=%d\n%s", code, out)
	}
}

// offerRelease publishes a release whose program only knows its version.
func (b *getSandbox) offerRelease(version string) {
	b.t.Helper()
	number := strings.TrimPrefix(version, "v")
	files := map[string]string{
		"yt2aorg": "#!/bin/sh\ncase \"$1\" in version) echo 'yt2aorg " + number + " (commit abc1234, built today)' ;; check) ;; *) exit 1 ;; esac\n",
	}
	for _, name := range []string{
		"systemd/yt2aorg.service", "openrc/yt2aorg", "freebsd/yt2aorg", "freebsd/newsyslog.conf", "launchd/org.yt2aorg.server.plist",
	} {
		files["deploy/"+name] = deployFile(b.t, name)
	}
	name, archive := "yt2aorg_"+number+"_linux_amd64.tar.gz", tarball(b.t, "", files)
	sum := sha256.Sum256([]byte(archive))
	base := "/github.com/4r04x4t/YT2Aorg/releases/download/" + version + "/"
	b.answers[base+name] = archive
	b.answers[base+"checksums.txt"] = hex.EncodeToString(sum[:]) + "  " + name + "\n"
	b.answers[getLatest] = `{"tag_name": "` + version + `"}`
	b.answers[getSource+"refs/tags/"+version] = b.sourceArchive(getCommit, b.setup)
}

// systemd reports a successful start even when the server ends at once.
func TestGetDoesNotCallACrashingServerReady(t *testing.T) {
	t.Parallel()

	box := newServiceSandbox(t)
	box.write("crash", "")
	out, code := box.run("--yes", "--service")
	if code != 1 || strings.Contains(out, "Ready:") || strings.Contains(out, "installed and started") {
		t.Errorf("code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "the queue is newer than this program", "the server stops", "commands-for-the-service")

	// Without keys it stops too, and the message says what is missing.
	box.remove("ready")
	out, code = box.run("--yes", "--service")
	if code != 0 || strings.Contains(out, "Ready:") {
		t.Errorf("no keys: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "setup is not finished", "Missing:", "[FAIL] Internet Archive keys", "runuser -u yt2aorg", "s3.php")
}

func TestGetKeepsAWorkingProgramWhenTheNewOneDoesNotStart(t *testing.T) {
	t.Parallel()

	box := newServiceSandbox(t)
	if out, code := box.run("--yes", "--service"); code != 0 {
		t.Fatalf("code=%d\n%s", code, out)
	}
	box.calls()
	before, err := os.ReadFile(box.path("usr/local/bin/yt2aorg"))
	if err != nil {
		t.Fatal(err)
	}
	box.write("broken", "")
	box.answers[getSource+"refs/heads/main"] = box.sourceArchive(strings.Repeat("f", 40), box.setup)
	out, code := box.run("--yes")
	if code != 1 || strings.Contains(out, "==> YT2Aorg is installed") || box.restarted() {
		t.Errorf("code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "cannot run here", "does not start on this computer", "nothing was replaced")
	entries, err := os.ReadDir(box.path("usr/local/bin"))
	after, readErr := os.ReadFile(box.path("usr/local/bin/yt2aorg"))
	if err != nil || readErr != nil || len(entries) != 1 || string(after) != string(before) {
		t.Errorf("the old program is gone: %v %v %v", entries, err, readErr)
	}
}

func (b *getSandbox) remove(name string) {
	b.t.Helper()
	if err := os.Remove(b.path(name)); err != nil {
		b.t.Fatal(err)
	}
}

func (b *getSandbox) touch(name string, when time.Time) {
	b.t.Helper()
	if err := os.Chtimes(b.path(name), when, when); err != nil {
		b.t.Fatal(err)
	}
}
