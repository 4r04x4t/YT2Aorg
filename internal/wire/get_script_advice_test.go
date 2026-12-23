//go:build !windows

package wire

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// People copy the command from an error message. Without their own options it
// would install the program they wanted to remove.
func TestGetRepeatsTheUsersOptionsInItsAdvice(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		id   string
		args []string
		want string
	}{
		"uninstall, no terminal": {id: "1000", args: []string{"--uninstall"}, want: "| sh -s -- --uninstall --yes\n"},
		"service, no terminal":   {id: "0", args: []string{"--service"}, want: "| sh -s -- --service --yes\n"},
		"uninstall, no rights":   {id: "1000", args: []string{"--uninstall", "--service", "--yes"}, want: "| sudo sh -s -- --uninstall --service --yes\n"},
		"no options":             {id: "1000", want: "| sh -s -- --yes\n"},
		"quotes":                 {id: "1000", args: []string{"--bin-dir", "it's mine"}, want: "| sh -s -- --bin-dir 'it'\\''s mine' --yes\n"},
	} {
		box := newGetSandbox(t)
		box.stub("id", "echo "+test.id)
		box.write("home/.local/bin/yt2aorg", "")
		if out, code := box.run(test.args...); code != 1 || !strings.HasSuffix(out, test.want) {
			t.Errorf("%s: code=%d, want %q at the end of:\n%s", name, code, test.want, out)
		}
	}
}

func TestGetSaysWhenThereIsNothingToRemove(t *testing.T) {
	t.Parallel()

	const dataHint = "Delete it yourself"
	box := newGetSandbox(t)
	box.write("var/lib/yt2aorg/jobs.sqlite", "")
	out, code := box.run("--yes", "--uninstall")
	if code != 1 || !strings.Contains(out, "there is no yt2aorg in "+box.path("home/.local/bin")) || !strings.Contains(out, "--bin-dir") || strings.Contains(out, dataHint) {
		t.Errorf("nothing: code=%d\n%s", code, out)
	}
	box.stub("yt2aorg", ":") // on the PATH, but in another directory
	if out, code := box.run("--yes", "--uninstall"); code != 1 || !strings.Contains(out, "--bin-dir "+box.path("stub")+"\n") {
		t.Errorf("elsewhere: code=%d\n%s", code, out)
	}

	// The data of a service that goes on running is not up for removal.
	box.write("etc/systemd/system/yt2aorg.service", "[Unit]\n")
	out, code = box.run("--yes", "--uninstall")
	if code != 1 || !strings.Contains(out, "| sudo sh -s -- --yes --uninstall\n") || strings.Contains(out, dataHint) {
		t.Errorf("service of root: code=%d\n%s", code, out)
	}
	box.write("home/.local/bin/yt2aorg", "")
	out, code = box.run("--yes", "--uninstall")
	if code != 0 || box.installed() || strings.Contains(out, box.path("var/lib/yt2aorg")) || !strings.Contains(out, "sudo") {
		t.Errorf("own program next to a service of root: code=%d\n%s", code, out)
	}
}

func TestGetTellsHowToRemoveAProgramInAnotherDirectory(t *testing.T) {
	t.Parallel()

	for _, home := range []string{"home", "link to home"} {
		box := newGetSandbox(t)
		box.stub("go", fakeGo)
		if err := os.Symlink("home", box.path("link to home")); err != nil {
			t.Fatal(err)
		}
		box.env = []string{"PWD=" + box.path(home)} // what the user's shell calls the directory
		dir := box.path(home + "/my tools")
		out, code := box.run("--yes", "--no-setup", "--bin-dir", "my tools")
		if code != 0 || !strings.Contains(out, "sh -s -- --bin-dir '"+dir+"' --uninstall\n") {
			t.Fatalf("%s: code=%d\n%s", home, code, out)
		}
		program := box.path("home/my tools/yt2aorg")
		if _, err := os.Stat(program); err != nil {
			t.Fatalf("%s: %v\n%s", home, err, out)
		}
		out, code = box.run("--yes", "--bin-dir", dir, "--uninstall")
		if _, err := os.Stat(program); code != 0 || err == nil {
			t.Errorf("%s: code=%d err=%v\n%s", home, code, err, out)
		}
	}
}

// The service has its own program and goes on with the old one.
func TestGetMentionsAServiceItCannotUpdate(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("go", fakeGo)
	box.write("etc/systemd/system/yt2aorg.service", "[Unit]\n")
	out, code := box.run("--yes", "--no-setup")
	if code != 0 || strings.Count(out, "service on this computer") != 2 {
		t.Fatalf("code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "is not updated", "| sudo sh -s -- --yes --no-setup", "YT2Aorg is installed", "is not updated")
}

// A dry run shows what the real run would refuse.
func TestGetDryRunShowsWhatWouldStopIt(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	out, code := box.run("--service", "--dry-run")
	if code != 0 {
		t.Fatalf("code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "without --dry-run", "stops here", "this account cannot manage the service", "sudo sh -s -- --service", "Dry run: nothing was changed.")
}

// "show_plan && confirm" would skip the question when the plan cannot be
// written to its end.
func TestGetNeverSkipsTheQuestion(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.hide("ffmpeg")
	box.stub("id", "echo 0")
	box.stub("apt-get", logCall)
	broken := strings.Replace(box.script, `stay as they are."`, `stay as they are." >&-`, 1)
	if broken == box.script {
		t.Fatal("the last line of the plan has changed")
	}
	box.script = broken
	if out, _ := box.run("--dry-run"); box.calls() != "" {
		t.Errorf("a dry run installs packages:\n%s", out)
	}
}

// Until a download program is installed nobody knows whether there is a release.
func TestGetPromisesNothingItDoesNotKnow(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("id", "echo 0")
	box.moveAway("real/curl")
	box.stub("apt-get", `case "$*" in *install*curl*) mv "$BOX/away/curl" "$BOX/real/" ;; esac`)
	box.write("proc/meminfo", "MemAvailable: 1000 kB\n") // enough for a release
	box.answers[getLatest] = `{"tag_name": "v1.2.3"}`
	box.answers[getSource+"refs/tags/v1.2.3"] = box.sourceArchive(getCommit, fakeInstaller)
	out, code := box.run("--yes", "--no-setup")
	if calls := box.calls(); code != 0 || !strings.Contains(calls, "--version v1.2.3") {
		t.Fatalf("code=%d calls=%s\n%s", code, calls, out)
	}
	assertInOrder(t, out, "download the newest release, or build it from source", "Installing system packages")
}

func TestGetExplainsACheckThatFailsItself(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("id", "echo 0")
	box.stub("go", fakeGo)
	box.env = []string{"HOME="}
	out, code := box.run("--yes", "--no-setup")
	if code != 0 || strings.Contains(out, "Missing:") || strings.Contains(out, "s3.php") || !strings.Contains(out, "Error: HOME is not defined") {
		t.Errorf("code=%d\n%s", code, out)
	}
}

func TestGetCleansUpBelowARelativeTemporaryDirectory(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("go", fakeGo)
	box.write("home/scratch/keep", "")
	box.env = []string{"TMPDIR=scratch"}
	out, code := box.run("--yes", "--no-setup")
	if code != 0 || !strings.Contains(out, box.path("home/scratch/yt2aorg-get.")) {
		t.Errorf("code=%d\n%s", code, out)
	}
	if entries, err := os.ReadDir(box.path("home/scratch")); err != nil || len(entries) != 1 {
		t.Errorf("left behind: %v %v", entries, err)
	}
}

// Deleting Go takes a while on a slow disk, so people press Ctrl-C again.
func TestGetFinishesTheCleanUpDespiteASecondCtrlC(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("go", fakeGo)
	box.write("slow", "")
	box.stub("rm", `: >"$BOX/removing"; sleep 1; exec /bin/rm "$@"`)
	cmd, out := box.command("--yes")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for _, moment := range []string{"started", "removing"} {
		box.waitFor(moment)
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
	}
	_ = cmd.Wait()
	box.assertNoLeftovers()
	if code := cmd.ProcessState.ExitCode(); code != 1 {
		t.Errorf("code=%d\n%s", code, out)
	}
}

// waitFor waits until a stub has written the file name.
func (b *getSandbox) waitFor(name string) {
	b.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(b.path(name)); err == nil {
			return
		} else if time.Now().After(deadline) {
			b.t.Fatalf("%s did not happen", name)
		}
	}
}
