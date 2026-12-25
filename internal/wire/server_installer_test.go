//go:build !windows

package wire

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// asProgram makes the test binary behave as yt2aorg, so that the scripts are tested
// with the real commands. Its value is the version.
const asProgram = "YT2AORG_TEST_AS_PROGRAM"

func TestMain(m *testing.M) {
	if version := os.Getenv(asProgram); version != "" {
		info := buildinfo.Info{Version: version, Commit: "abc", Date: "today"}
		os.Exit(cli.Execute(context.Background(), os.Args[1:], os.Stdout, os.Stderr, info, Deps(OS(), info)))
	}
	os.Exit(m.Run())
}

// careSandbox is a private computer with a server bundle, see getSandbox. The account of
// the service is the user who runs the test.
type careSandbox struct {
	*getSandbox
	bundle string
	// input is what the user types into a terminal; "" is no terminal.
	input string
}

func newCareSandbox(t *testing.T) *careSandbox {
	t.Helper()
	box := &careSandbox{getSandbox: newServiceSandbox(t)}
	for _, name := range []string{"cut", "wc", "sort", "basename", "awk", "du", "touch", "readlink"} {
		real, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, box.path("real/"+name)); err != nil && !os.IsExist(err) {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"getent": `[ -e "$BOX/account" ] || exit 2
[ "$1" != passwd ] || echo "yt2aorg:x:999:999::$BOX/var/lib/yt2aorg:/usr/sbin/nologin"`,
		"id":         `case "$*" in -u) echo 0 ;; *) [ -e "$BOX/account" ] ;; esac`,
		"useradd":    logCall + "\n" + `: >"$BOX/account"`,
		"groupadd":   logCall,
		"userdel":    logCall + "\n" + `rm -f "$BOX/account"`,
		"pgrep":      `[ -e "$BOX/processes" ]`,
		"uptime":     "echo up 3 days",
		"journalctl": `cat "$BOX/journal"`,
		"systemctl": logCall + `
case "$1" in
restart | start) : >"$BOX/running" ;;
stop) rm -f "$BOX/running" ;;
disable) rm -f "$BOX/running" ;;
is-active) [ -e "$BOX/running" ] ;;
cat) cat "$BOX/etc/systemd/system/yt2aorg.service" ;;
show) echo "MemoryPeak=18900000000" ;;
esac`,
	} {
		box.stub(name, body)
	}
	box.write("etc/os-release", "PRETTY_NAME=\"Ubuntu 26.04 LTS\"\n")
	box.write("proc/mounts", "/dev/sda1 / ext4 rw 0 0\n")
	box.write("etc/needrestart/conf.d/README", "the folder of the distribution")
	box.write("journal", "")
	if err := os.Chmod(box.path("var"), 0o700); err != nil && !os.IsNotExist(err) { // #nosec G302 -- a folder
		t.Fatal(err)
	}
	box.setup = strings.ReplaceAll(box.setup, "[ -t 0 ] && [ -t 1 ]; }", `[ -n "${TYPED:-}" ]; }`)
	box.makeBundle("1.0.0")
	return box
}

// program is a yt2aorg of that version, with the real commands of this one.
func (b *careSandbox) program(version string) string {
	b.t.Helper()
	self, err := os.Executable()
	if err != nil {
		b.t.Fatal(err)
	}
	// setup would download yt-dlp.
	return "#!/bin/sh\n[ \"$1\" != setup ] || { [ -z \"$YT2AORG_HOME\" ] || { mkdir -p \"$YT2AORG_HOME/bin\"; : >\"$YT2AORG_HOME/bin/yt-dlp\"; }; echo \"setup $*\"; exit 0; }\n[ \"$1\" != check ] || exit 0\n" +
		asProgram + "=" + version + " exec " + shellQuote(self) + " \"$@\"\n"
}

func (b *careSandbox) makeBundle(version string) {
	b.t.Helper()
	b.makeBundleOf(version, b.program(version))
}

func (b *careSandbox) makeBundleOf(version, program string) {
	b.t.Helper()
	b.bundle = b.path("home/bundle-" + version)
	unit := strings.ReplaceAll(deployFile(b.t, "systemd/yt2aorg.service"), "/var/lib/", b.root+"/var/lib/")
	files := map[string]string{"yt2aorg": program, "deploy/install.sh": b.setup, "deploy/systemd/yt2aorg.service": unit}
	archive, name := tarball(b.t, "", files), "yt2aorg_"+version+"_linux_amd64.tar.gz"
	sum := sha256.Sum256([]byte(archive))
	b.write("home/bundle-"+version+"/"+name, archive)
	b.write("home/bundle-"+version+"/checksums.txt", hex.EncodeToString(sum[:])+"  "+name+"\n")
	b.write("home/bundle-"+version+"/get.sh", b.script)
}

func (b *careSandbox) sh(script string, args ...string) (string, int) {
	b.t.Helper()
	cmd := exec.CommandContext(b.t.Context(), "sh", append([]string{script}, args...)...) // #nosec G204 -- fixed test arguments
	cmd.Dir = b.path("home")
	cmd.Stdin = strings.NewReader(b.input)
	cmd.Env = append([]string{
		"PATH=" + b.path("stub") + ":" + b.path("real"), "HOME=" + b.path("home"), "TMPDIR=" + b.path("tmp"), "BOX=" + b.root, "LANG=C", "TYPED=" + b.input,
	}, b.env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		b.t.Fatal(err)
	}
	b.assertNoLeftovers()
	return out.String(), cmd.ProcessState.ExitCode()
}

// install runs the bundle as in "sudo sh bundle/get.sh".
func (b *careSandbox) install(args ...string) (string, int) {
	b.t.Helper()
	return b.sh(b.bundle+"/get.sh", append([]string{"--yes"}, args...)...)
}

// mustInstall is an installation that succeeds. It forgets the calls.
func (b *careSandbox) mustInstall(args ...string) string {
	b.t.Helper()
	out, code := b.install(args...)
	if code != 0 {
		b.t.Fatalf("code=%d\n%s", code, out)
	}
	b.calls()
	return out
}

func (b *careSandbox) helper(args ...string) (string, int) {
	b.t.Helper()
	return b.sh(b.path("usr/local/sbin/yt2aorg-server"), args...)
}

func (b *careSandbox) read(name string) string {
	b.t.Helper()
	content, err := os.ReadFile(b.path(name))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(content)
}

func (b *careSandbox) exists(name string) bool {
	_, err := os.Lstat(b.path(name))
	return err == nil
}

const careHome = "var/lib/yt2aorg"

// queue is the job list of the service.
func (b *careSandbox) queue(statements ...string) {
	b.t.Helper()
	b.write(careHome+"/.keep", "")
	b.env = append(b.env, "YT2AORG_HOME="+b.path(careHome))
	if out, code := b.sh(b.path("usr/local/bin/yt2aorg"), "jobs", "list"); code != 0 {
		b.t.Fatal(out)
	}
	b.env = b.env[:len(b.env)-1]
	execute(b.t, b.path(careHome+"/jobs.sqlite"), statements...)
}

func (b *careSandbox) overview(path string) domain.QueueOverview {
	b.t.Helper()
	dir := b.t.TempDir()
	content := b.read(path)
	if err := os.WriteFile(filepath.Join(dir, queueFile), []byte(content), 0o600); err != nil {
		b.t.Fatal(err)
	}
	s := newCareServerAt(b.t, dir)
	overview, err := s.care.Overview(b.t.Context(), s.cfg, s.paths)
	if err != nil {
		b.t.Fatal(err)
	}
	return overview.QueueOverview
}

const (
	runsUpload = `UPDATE jobs SET state = 'uploading', lease_expires = '2099-01-01T00:00:00Z' WHERE id = 'one'`
	oneJob     = `INSERT INTO jobs (id, url, options, state, not_before, created_at, updated_at)
		VALUES ('one', 'https://video.example/one', '{}', 'queued', '', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`
)

func TestBundleInstallsACompleteServerWithOneCommand(t *testing.T) {
	t.Parallel()

	box := newCareSandbox(t)
	box.write("etc/systemd/system/yt2aorg-record.service", "[Unit]\n") // an old one, made by hand
	// Its rule does not cover the new service, and must not keep the installer from writing one.
	const byHand = "$nrconf{override_rc}{qr(^yt2aorg-)} = 0;\n"
	box.write("etc/needrestart/conf.d/50-yt2aorg.conf", byHand)
	out, code := box.install()
	if code != 0 {
		t.Fatalf("code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "take version 1.0.0 from", "verify its checksum", "install and start the background service",
		"with pauses of 3 to 6 minutes", "not set up by this installer", "yt2aorg-record.service", "systemctl disable --now NAME",
		"installed and started", "Version:  1.0.0", "yt2aorg-server --logs")
	calls := box.calls()
	assertInOrder(t, calls, "useradd --system", "systemctl enable yt2aorg.service", "systemctl restart yt2aorg.service")
	if strings.Contains(calls, "curl") || strings.Contains(calls, "yt2aorg-record") {
		t.Errorf("calls:\n%s", calls)
	}
	if config := box.read(careHome + "/config.yaml"); !strings.Contains(config, "sleep_min: 3m") {
		t.Errorf("config.yaml:\n%s", config)
	}
	rule := box.read("etc/needrestart/conf.d/50-yt2aorg-service.conf")
	if !strings.Contains(rule, `$nrconf{override_rc}->{qr(^yt2aorg\.service$)} = 0;`) {
		t.Errorf("needrestart:\n%s", rule)
	}
	if box.read("etc/needrestart/conf.d/50-yt2aorg.conf") != byHand {
		t.Error("a rule that somebody wrote by hand was changed")
	}
	if perl, err := exec.LookPath("perl"); err == nil {
		cmd := exec.CommandContext(t.Context(), perl, "-e", `our %nrconf; eval do { local $/; <STDIN> }; die $@ if $@;
			my ($re) = keys %{$nrconf{override_rc}}; exit !("yt2aorg.service" =~ /$re/ && "xyt2aorg.service" !~ /$re/)`) // #nosec G204 -- fixed program
		cmd.Stdin = strings.NewReader(rule)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("perl does not understand the rule: %v %s", err, out)
		}
	}

	out, code = box.install()
	if code != 0 || box.restarted() || !strings.Contains(out, "goes on without a restart") || !strings.Contains(out, "keep the program") {
		t.Errorf("same version: code=%d\n%s", code, out)
	}
	if box.exists("var/backups/yt2aorg") {
		t.Error("nothing was replaced, but there is a backup")
	}
}

func TestBundleIsCheckedBeforeItIsUsed(t *testing.T) {
	t.Parallel()

	box := newCareSandbox(t)
	name := "home/bundle-1.0.0/yt2aorg_1.0.0_linux_amd64.tar.gz"
	good := box.read(name)
	box.write(name, good+"x")
	if out, code := box.install(); code != 1 || !strings.Contains(out, "does not match its SHA-256 checksum") || box.exists("usr/local/bin/yt2aorg") {
		t.Errorf("damaged: code=%d\n%s", code, out)
	}
	box.write(name, good)
	box.write("home/bundle-1.0.0/yt2aorg_2.0.0_linux_amd64.tar.gz", good)
	if out, code := box.install(); code != 1 || !strings.Contains(out, "more than one program") {
		t.Errorf("two programs: code=%d\n%s", code, out)
	}
}

// An update must not cut off an upload or a recording without a question.
func TestUpdateWaitsForAnUpload(t *testing.T) {
	t.Parallel()

	box := newCareSandbox(t)
	box.mustInstall()
	box.queue(oneJob, runsUpload)
	before := box.read("usr/local/bin/yt2aorg")
	box.makeBundle("2.0.0")

	out, code := box.install()
	calls := box.calls()
	if code != 1 || box.read("usr/local/bin/yt2aorg") != before || strings.Contains(calls, "systemctl stop") || strings.Contains(calls, "restart") {
		t.Fatalf("no terminal: code=%d\n%s\n%s", code, out, calls)
	}
	assertInOrder(t, out, "stops and asks", "uploads: 1", "cut off an upload", "so that nothing is cut off", "Nothing was changed", "--wait")

	// The upload ends while the installer waits.
	box.stub("sleep", `[ "$1" != 15 ] || sqlite3 "$BOX/`+careHome+`/jobs.sqlite" "UPDATE jobs SET state = 'done'"`)
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 is not installed")
	}
	if err := os.Symlink(sqlite, box.path("real/sqlite3")); err != nil {
		t.Fatal(err)
	}
	out, code = box.install("--wait")
	if code != 0 || !strings.Contains(out, "Version:  2.0.0") {
		t.Fatalf("--wait: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "waits for the end of an upload", "going on by itself", "saved the job list", "Before:   1.0.0")
	assertInOrder(t, box.calls(), "systemctl stop yt2aorg.service", "systemctl restart yt2aorg.service")
	backups, err := filepath.Glob(box.path("var/backups/yt2aorg/*"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("%v %v", backups, err)
	}
	box.assertBackup(backups[0], before)
}

// assertBackup checks a backup of version 1.0.0 whose only job is done.
func (b *careSandbox) assertBackup(dir, program string) {
	t, box := b.t, b
	t.Helper()
	relative, _ := filepath.Rel(box.root, dir)
	if saved := box.overview(relative + "/jobs.sqlite"); saved.Jobs[domain.JobDone] != 1 {
		t.Errorf("the backup holds %+v", saved)
	}
	if box.read(relative+"/yt2aorg") != program || !strings.Contains(box.read(relative+"/version"), "1.0.0") || !strings.Contains(box.read(relative+"/config.yaml"), "3m") {
		t.Error("the backup is not complete")
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("others can open the backup: %v %v", info, err)
	}
}

func TestUpdateCutsOffOnlyWhenAsked(t *testing.T) {
	t.Parallel()

	box := newCareSandbox(t)
	box.mustInstall()
	box.queue(oneJob, runsUpload)
	box.makeBundle("2.0.0")
	if out, code := box.install("--interrupt"); code != 0 || !strings.Contains(out, "going on, as you wish") {
		t.Errorf("--interrupt: code=%d\n%s", code, out)
	}
	// The same questions in a terminal.
	for typed, want := range map[string]string{"\n": "you did not want to cut anything off", "c\n": "going on, as you wish"} {
		out, _ := installerCall(t, "linux", `interactive() { :; }
care_available() { :; }
server_runs() { :; }
run_program() { echo state; return 3; }
settle "Nothing was changed" <<END
`+typed+`END`, nil)
		if !strings.Contains(out, want) {
			t.Errorf("%q: %s", typed, out)
		}
	}
}

func TestUpdateReplacesNothingWithoutAGoodBackup(t *testing.T) {
	t.Parallel()

	box := newCareSandbox(t)
	box.mustInstall()
	box.queue(oneJob)
	before := box.read("usr/local/bin/yt2aorg")
	// A program whose copies are damaged on their way.
	box.makeBundleOf("2.0.0", strings.Replace(box.program("2.0.0"), "\n[", "\n[ \"$1 $2 $3\" != 'server backup -' ] || { echo damaged; echo 'format 15' >&2; echo 'sha256 1234' >&2; exit 0; }\n[", 1))
	out, code := box.install()
	if code != 1 || box.read("usr/local/bin/yt2aorg") != before || box.restarted() {
		t.Errorf("code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "does not match its checksum", "the backup of the job list failed", "nothing was replaced")
	if entries, err := os.ReadDir(box.path("var/backups/yt2aorg")); err != nil || len(entries) != 0 {
		t.Errorf("a bad backup stays: %v %v", entries, err)
	}
}

func TestRollbackReturnsToTheVersionBefore(t *testing.T) {
	t.Parallel()

	box := newCareSandbox(t)
	box.mustInstall()
	box.queue(oneJob)
	box.makeBundle("2.0.0")
	box.mustInstall()
	execute(t, box.path(careHome+"/jobs.sqlite"), "UPDATE jobs SET state = 'done'")
	out, code := box.helper("--rollback")
	if code != 0 || !strings.Contains(box.read("usr/local/bin/yt2aorg"), asProgram+"=1.0.0") {
		t.Fatalf("code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "going back to yt2aorg 1.0.0", "it stays as it is", "--rollback again returns to it", "installed and started the earlier version")
	if now := box.overview(careHome + "/jobs.sqlite"); now.Jobs[domain.JobDone] != 1 {
		t.Errorf("the job list changed: %+v", now)
	}
	assertInOrder(t, box.calls(), "systemctl stop", "systemctl daemon-reload", "systemctl start")
}

// The first versions had none of the commands that the installer uses.
func TestAVersionWithoutTheseCommandsCanBeUpdatedAndComeBack(t *testing.T) {
	t.Parallel()

	box := newCareSandbox(t)
	box.makeBundleOf("0.1.0", strings.Replace(box.program("0.1.0"), "\n[", "\n[ \"$1\" != server ] || exit 1\n[", 1))
	box.mustInstall("--no-setup")
	box.queue(oneJob, runsUpload)
	box.makeBundle("2.0.0")
	if out, code := box.install(); code != 1 || !strings.Contains(out, "uploads: 1") {
		t.Errorf("the new program does not look into the queue: code=%d\n%s", code, out)
	}
	box.mustInstall("--interrupt")
	for _, version := range []string{"0.1.0", "2.0.0"} {
		out, code := box.helper("--rollback", "--interrupt")
		if code != 0 || !strings.Contains(box.read("usr/local/bin/yt2aorg"), asProgram+"="+version) {
			t.Fatalf("back to %s: code=%d\n%s", version, code, out)
		}
	}
}

// An older program cannot read the new job list. What it would forget has to be said.
func TestRollbackToAnOlderJobListAsksFirst(t *testing.T) {
	t.Parallel()

	box := newCareSandbox(t)
	box.mustInstall()
	box.queue(oneJob)
	box.makeBundle("2.0.0")
	box.mustInstall()
	backups, _ := filepath.Glob(box.path("var/backups/yt2aorg/*"))
	relative, _ := filepath.Rel(box.root, backups[0])
	// The backup is one of the first version.
	old := filepath.Join(oldServer(t), queueFile)
	content, err := os.ReadFile(old) // #nosec G304 -- a file of this test
	if err != nil {
		t.Fatal(err)
	}
	box.write(relative+"/jobs.sqlite", string(content))
	box.write(relative+"/format", "format 4\n")
	out, code := box.helper("--rollback")
	if code != 1 || !strings.Contains(out, "It could send those again") || !strings.Contains(out, "--forget-newer-jobs") ||
		!strings.Contains(box.read("usr/local/bin/yt2aorg"), asProgram+"=2.0.0") || strings.Contains(box.calls(), "systemctl stop") {
		t.Fatalf("code=%d\n%s", code, out)
	}
	out, code = box.helper("--rollback", "--forget-newer-jobs")
	if code != 0 || !strings.Contains(box.read("usr/local/bin/yt2aorg"), asProgram+"=1.0.0") {
		t.Fatalf("code=%d\n%s", code, out)
	}
	if now := box.overview(careHome + "/jobs.sqlite"); now.Format != 4 || now.Jobs[domain.JobFailed] != 2 {
		t.Errorf("the old job list is not back: %+v", now)
	}
	// And back to where it began, although the old program knows no format 15.
	if out, code := box.helper("--rollback", "--forget-newer-jobs"); code != 0 || box.overview(careHome+"/jobs.sqlite").Format == 4 {
		t.Errorf("forth again: code=%d\n%s", code, out)
	}
}

func TestLogsHoldNoSecretOfTheService(t *testing.T) {
	t.Parallel()

	box := newCareSandbox(t)
	box.mustInstall()
	box.queue(oneJob)
	box.write(careHome+"/ia.ini", "[s3]\naccess = "+fakeAccess+"\nsecret = "+fakeSecret+"\n")
	box.write(careHome+"/telegram-token", fakeToken+"\n")
	box.write(careHome+"/telegram-token.old", "7000000009:AAolderolderolderolderolderolderold\n")
	box.write("journal", "2026-12-25T12:00:00+0000 yt2aorg[7]: key "+fakeAccess+" and "+fakeSecret+" and "+fakeToken+" for https://video.example/one\n"+
		"2026-12-25T12:00:00+0000 systemd[1]: yt2aorg.service: Main process exited, code=killed, status=9/KILL\n")
	out, code := box.helper("--logs", "--output", "logs.tar.gz")
	if code != 0 || !strings.Contains(out, "made logs.tar.gz") {
		t.Fatalf("code=%d\n%s", code, out)
	}
	files := readBundle(t, []byte(box.read("home/logs.tar.gz")))
	names := make([]string, 0, len(files))
	for name, text := range files {
		names = append(names, name)
		for _, secret := range []string{fakeAccess, fakeSecret, fakeToken, "AAolder", "video.example/one", box.root + "/home"} {
			if strings.Contains(text, secret) {
				t.Errorf("%s holds %q", name, secret)
			}
		}
	}
	slices.Sort(names)
	want := []string{"README.txt", "journal.log", "problems.txt", "service.txt", "settings.txt", "state.txt", "system.txt", "unit.txt", "versions.txt"}
	if !slices.Equal(names, want) {
		t.Errorf("files: %v", names)
	}
	for name, want := range map[string]string{"journal.log": "code=killed", "system.txt": "Ubuntu 26.04", "service.txt": "MemoryPeak=18900000000", "unit.txt": "NoNewPrivileges=true"} {
		if !strings.Contains(files[name], want) {
			t.Errorf("%s lacks %q:\n%s", name, want, files[name])
		}
	}
	if info, err := os.Stat(box.path("home/logs.tar.gz")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info, err)
	}
}

func TestLogsAreNotWrittenWhenInDoubt(t *testing.T) {
	t.Parallel()

	box := newCareSandbox(t)
	box.mustInstall()
	box.write("home/logs.tar.gz", "an older file")
	if out, code := box.helper("--logs", "--output", "logs.tar.gz"); code != 1 || !strings.Contains(out, "exists already") {
		t.Errorf("again: code=%d\n%s", code, out)
	}
	// Nobody can tell whether a key is in the log that nobody can read.
	if err := os.Mkdir(box.path(careHome+"/telegram-token"), 0o700); err != nil {
		t.Fatal(err)
	}
	if out, code := box.helper("--logs", "--output", "other.tar.gz"); code != 1 || box.exists("home/other.tar.gz") || !strings.Contains(out, "nothing private can get out") {
		t.Errorf("unreadable: code=%d\n%s", code, out)
	}
}

// fullServer is an installation with everything that a removal must find or leave.
func fullServer(t *testing.T) *careSandbox {
	t.Helper()
	box := newCareSandbox(t)
	box.mustInstall()
	box.queue(oneJob)
	box.makeBundle("2.0.0")
	box.mustInstall()
	execute(t, box.path(careHome+"/jobs.sqlite"), runsUpload)
	box.write(careHome+"/work/yt2aorg-kept-one/video.mkv", "12345")
	for _, name := range []string{
		"srv/photos/holiday.jpg", "home/.config/internetarchive/ia.ini", "etc/systemd/system/yt2aorg-record.service",
		"etc/systemd/system/other.service", "etc/systemd/system/yt2aorg.service.d/work.conf", "etc/needrestart/conf.d/50-other.conf",
		"var/lib/other/data", "usr/local/bin/other",
	} {
		box.write(name, "not from the installer")
	}
	// A link that leads out of the folder.
	if err := os.Symlink(box.path("srv/photos"), box.path(careHome+"/work/elsewhere")); err != nil {
		t.Fatal(err)
	}
	return box
}

var (
	installedPaths = []string{
		careHome, "var/backups/yt2aorg", "usr/local/bin/yt2aorg", "usr/local/sbin/yt2aorg-server",
		"etc/systemd/system/yt2aorg.service", "etc/needrestart/conf.d/50-yt2aorg-service.conf",
	}
	otherPaths = []string{
		"srv/photos/holiday.jpg", "home/.config/internetarchive/ia.ini", "etc/systemd/system/yt2aorg-record.service",
		"etc/systemd/system/other.service", "etc/systemd/system/yt2aorg.service.d/work.conf", "etc/needrestart/conf.d/50-other.conf",
		"etc/needrestart/conf.d/README", "var/lib/other/data", "usr/local/bin/other",
	}
)

// tree lists everything on the computer besides the notes of the stubs.
func (b *careSandbox) tree() (names []string) {
	b.t.Helper()
	for _, top := range []string{"etc", "var", "usr", "srv"} {
		err := filepath.WalkDir(b.path(top), func(path string, _ fs.DirEntry, err error) error {
			names = append(names, path)
			return err
		})
		if err != nil {
			b.t.Fatal(err)
		}
	}
	return slices.DeleteFunc(names, func(name string) bool { return strings.Contains(name, queueFile+"-") })
}

func TestRemoveEverythingShowsTheListAndAsks(t *testing.T) {
	t.Parallel()

	box := fullServer(t)
	before := box.tree()
	for name, test := range map[string]struct {
		args  []string
		input string
		code  int
		want  string
	}{
		"dry run":     {args: []string{"--dry-run"}, want: "dry run: nothing was deleted"},
		"no terminal": {code: 1, want: "add --yes-delete-everything"},
		"no":          {input: "n\nno\n", code: 1, want: "nothing was deleted"},
		"yes":         {input: "n\nyes\n", code: 1, want: "nothing was deleted"},
	} {
		box.input = test.input
		out, code := box.helper(append([]string{"--remove-everything"}, test.args...)...)
		if code != test.code || !strings.Contains(out, test.want) || !slices.Equal(box.tree(), before) || strings.Contains(box.calls(), "disable") {
			t.Errorf("%s: code=%d\n%s", name, code, out)
		}
		for _, path := range installedPaths {
			if !strings.Contains(out, "  "+box.path(path)) {
				t.Errorf("%s: %s is not on the list\n%s", name, path, out)
			}
		}
		assertInOrder(t, out, "deletes exactly", "This stays:", "yt2aorg.service.d", "yt2aorg-record.service", "internetarchive",
			"What is lost", "uploads: 1", "not uploaded yet: 1")
	}
}

func TestRemoveEverythingLeavesTheRestAlone(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		args  []string
		input string
	}{
		"flag":  {args: []string{"--yes-delete-everything"}},
		"typed": {input: "y\nDELETE\n"},
	} {
		box := fullServer(t)
		box.input = test.input
		out, code := box.helper(append([]string{"--remove-everything"}, test.args...)...)
		if code != 0 || !strings.Contains(out, "YT2Aorg is gone") {
			t.Fatalf("%s: code=%d\n%s", name, code, out)
		}
		for _, path := range installedPaths {
			if box.exists(path) {
				t.Errorf("%s: %s is still there\n%s", name, path, out)
			}
		}
		for _, path := range otherPaths {
			if !box.exists(path) {
				t.Errorf("%s: %s is gone", name, path)
			}
		}
		assertInOrder(t, box.calls(), "systemctl disable --now yt2aorg.service", "systemctl daemon-reload", "userdel yt2aorg")
		bundles, err := filepath.Glob(box.path("home/yt2aorg-support-*.tar.gz"))
		if err != nil || len(bundles) != strings.Count(test.input, "y\n") {
			t.Errorf("%s: support files %v %v", name, bundles, err)
		}
		// The second time there is nothing left.
		box.input = ""
		out, code = box.sh(box.bundle+"/get.sh", "--remove-everything", "--yes-delete-everything")
		if code != 0 || !strings.Contains(out, "nothing is deleted") {
			t.Errorf("%s: again: code=%d\n%s", name, code, out)
		}
	}
}

func TestRemoveEverythingStopsBeforeItDeletesTooMuch(t *testing.T) {
	t.Parallel()

	box := fullServer(t)
	remove := func() (string, int) { return box.helper("--remove-everything", "--yes-delete-everything") }
	before := box.tree()
	box.write("proc/mounts", "/dev/sda1 / ext4 rw 0 0\n/dev/sdb1 "+box.path(careHome+"/work")+" ext4 rw 0 0\n")
	if out, code := remove(); code != 1 || !strings.Contains(out, "is mounted at") || !slices.Equal(box.tree(), before) {
		t.Errorf("mounted: code=%d\n%s", code, out)
	}
	box.write("proc/mounts", "")
	box.write("processes", "")
	if out, code := remove(); code != 1 || !strings.Contains(out, "still run") || !slices.Equal(box.tree(), before) {
		t.Errorf("processes: code=%d\n%s", code, out)
	}
	box.remove("processes")

	// The folder was moved to another disk, with a link in its place.
	if err := os.Rename(box.path(careHome), box.path("srv/moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(box.path("srv/moved"), box.path(careHome)); err != nil {
		t.Fatal(err)
	}
	box.write("etc/needrestart/conf.d/50-yt2aorg-service.conf", "written by hand")
	out, code := remove()
	if code != 0 || !box.exists("srv/moved/jobs.sqlite") || !box.exists(careHome) || !box.exists("etc/needrestart/conf.d/50-yt2aorg-service.conf") {
		t.Errorf("link: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "50-yt2aorg-service.conf: this installer did not write it", "it is a link to another place")
}

func TestUninstallKeepsTheDataAndSaysWhere(t *testing.T) {
	t.Parallel()

	box := fullServer(t)
	if out, code := box.install("--uninstall"); code != 1 || !strings.Contains(out, "Nothing was removed") || !box.exists("usr/local/bin/yt2aorg") {
		t.Fatalf("an upload runs: code=%d\n%s", code, out)
	}
	out, code := box.install("--uninstall", "--interrupt")
	if code != 0 || box.exists("usr/local/bin/yt2aorg") || box.exists("etc/needrestart/conf.d/50-yt2aorg-service.conf") || !box.exists(careHome+"/jobs.sqlite") {
		t.Errorf("code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "still in "+box.path(careHome), "backups made before updates", "yt2aorg-server --remove-everything")
	if out, code := box.helper("--remove-everything", "--yes-delete-everything"); code != 0 || box.exists(careHome) || !strings.Contains(out, "This cannot be told") {
		t.Errorf("afterwards: code=%d\n%s", code, out)
	}
}

func TestInstallTakesOverAnOldServer(t *testing.T) {
	t.Parallel()

	box := newCareSandbox(t)
	old := oldServer(t)
	out, code := box.install("--take-over", old)
	if code != 0 {
		t.Fatalf("code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "take over the jobs and channels of "+old, "Taken over: 3 jobs, 1 watched channels, and the memory of 2 refused uploads",
		"NOT taken over", "Do not start the old server again", "installed and started")
	if now := box.overview(careHome + "/jobs.sqlite"); now.Refused != 2 || !now.Held || now.Jobs[domain.JobBlocked] != 2 {
		t.Errorf("%+v", now)
	}

	empty := newCareSandbox(t)
	if out, code := empty.install("--take-over", t.TempDir()); code != 1 || !strings.Contains(out, "there is no job list in") || empty.exists("usr/local/bin/yt2aorg") {
		t.Errorf("empty folder: code=%d\n%s", code, out)
	}
}

func TestTakeOverSeesAServerThatStillRuns(t *testing.T) {
	t.Parallel()

	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("this needs /proc")
	}
	dir := filepath.Join(t.TempDir(), "with [odd] name")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, queueFile)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	call := "take_over=" + shellQuote(dir) + "; find_old_queue; echo \"found $old_queue\""
	if out, code := installerCall(t, "linux", call, nil); code != 0 || !strings.Contains(out, "found "+path) {
		t.Errorf("stopped: code=%d\n%s", code, out)
	}
	open, err := os.Open(path) // #nosec G304 -- a file of this test
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = open.Close() }()
	if out, code := installerCall(t, "linux", call, nil); code != 1 || !strings.Contains(out, "the old server still uses") {
		t.Errorf("running: code=%d\n%s", code, out)
	}
}

func TestInstallScriptsAreInTheRelease(t *testing.T) {
	t.Parallel()

	if !strings.Contains(repositoryFile(t, ".goreleaser.yaml"), "- deploy/install.sh\n") {
		t.Error("a release lacks install.sh, which a bundle needs")
	}
}
