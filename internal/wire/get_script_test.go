//go:build !windows

package wire

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

func TestGetExplainsItselfAndStopsWithoutConsent(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		args   []string
		answer string
		code   int
		want   string
	}{
		"no terminal": {code: 1, want: "add --yes"},
		"dry run":     {args: []string{"--dry-run"}, want: "Dry run: nothing was changed."},
		"answer no":   {answer: "n\n", want: "Nothing was changed."},
		"no answer":   {answer: "", code: 1, want: "nothing was changed"},
		"remove":      {args: []string{"--uninstall"}, code: 1, want: "remove the program"},
	} {
		box := newGetSandbox(t)
		box.hide("ffmpeg")
		box.stub("sudo", `echo "sudo $*" >>"$BOX/calls"`)
		box.stub("apt-get", `echo "apt-get $*" >>"$BOX/calls"`)
		if test.answer != "" {
			box.write("tty", test.answer)
		}
		if name == "remove" {
			box.write("home/.local/bin/yt2aorg", "")
		}
		out, code := box.run(test.args...)
		if code != test.code || !strings.Contains(out, "This is what it will do:") || !strings.Contains(out, test.want) {
			t.Errorf("%s: code=%d\n%s", name, code, out)
		}
		if name != "remove" {
			assertInOrder(t, out, "apt-get install -y", "ffmpeg\n", "no release has been published yet", "go.dev", "/.local/bin/yt2aorg", "yt-dlp and Deno")
		}
		if calls := box.calls(); calls != "" || box.installed() != (name == "remove") {
			t.Errorf("%s: it changed something: %s", name, calls)
		}
	}
}

func TestGetBuildsAndUpdatesFromSource(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.offerGo("")
	box.env = []string{
		"GOFLAGS=-mod=vendor", "GOROOT=/elsewhere", "GO111MODULE=off", "GOAMD64=v4", "GOEXPERIMENT=nosuch", "GOCACHEPROG=/elsewhere/prog",
		"GOPROXY=https://proxy.example",
	}
	out, code := box.run("--yes")
	if code != 0 {
		t.Fatalf("code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "build version main-1a2b3c4 from the source on GitHub (main)", "downloading Go 1.27.6", "installed yt2aorg main-1a2b3c4 (commit 1a2b3c4,",
		"setup --non-interactive --skip-keys", "YT2Aorg is installed",
		"[FAIL] Internet Archive keys", "fix: run setup", "/bin/yt2aorg setup", "archive.org/account/s3.php",
		"archive --dry-run", "/bin/yt2aorg serve", "--uninstall")
	if strings.Contains(out, "Web:") || strings.Contains(out, "[ok  ]") || strings.Contains(out, "Something is missing") {
		t.Errorf("the summary shows too much:\n%s", out)
	}
	// Go refuses to read version information from another user's git tree.
	assertInOrder(t, box.calls(), "go build", "-trimpath", "-buildvcs=false", "./cmd/yt2aorg")
	environment, err := os.ReadFile(box.path("build-env"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"CGO_ENABLED=0", "GOTOOLCHAIN=local", "GOFLAGS=-modcacherw", "GOPROXY=https://proxy.example", "\nHOME=" + box.path("tmp"), "GOMODCACHE=" + box.path("tmp"), "GOCACHE=" + box.path("tmp")} {
		if !strings.Contains(string(environment), want) {
			t.Errorf("the build runs without %s:\n%s", want, environment)
		}
	}
	for _, name := range []string{"GOROOT", "GO111MODULE", "GOAMD64", "GOEXPERIMENT", "GOCACHEPROG"} {
		if strings.Contains(string(environment), "\n"+name+"=") {
			t.Errorf("the user's %s changes the build:\n%s", name, environment)
		}
	}
}

func TestGetUpdatesAndRemovesTheProgramButKeepsData(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("go", fakeGo)
	if out, code := box.run("--yes", "--no-setup"); code != 0 {
		t.Fatalf("code=%d\n%s", code, out)
	}
	box.calls()
	box.write("home/.config/yt2aorg/config.yaml", "threads: {}\n")

	// The same commit is not built again, so the memory for that is not needed.
	box.write("proc/meminfo", "MemAvailable: 1000 kB\n")
	out, code := box.run("--yes", "--no-setup")
	box.write("proc/meminfo", "MemAvailable: 4000000 kB\n")
	if code != 0 || !strings.Contains(out, "it was this version before") || strings.Contains(box.calls(), "build") {
		t.Errorf("repeat: code=%d\n%s", code, out)
	}
	box.answers[getSource+"refs/heads/main"] = box.sourceArchive(strings.Repeat("f", 40), box.setup)
	out, code = box.run("--yes", "--no-setup")
	if code != 0 {
		t.Fatalf("update: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "in place of yt2aorg main-1a2b3c4", "Version:  main-fffffff", "Before:   main-1a2b3c4")

	out, code = box.run("--yes", "--uninstall")
	if code != 0 || box.installed() {
		t.Fatalf("uninstall: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "Your data was left in place", box.path("home/.config/yt2aorg"))
	if data, err := os.ReadFile(box.path("home/.config/yt2aorg/config.yaml")); err != nil || string(data) != "threads: {}\n" {
		t.Errorf("the configuration changed: %q %v", data, err)
	}
}

func TestGetNeverRunsAToolchainWithAWrongChecksum(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.offerGo(strings.Repeat("0", 64))
	out, code := box.run("--yes")
	if code != 1 || !strings.Contains(out, "does not match its published SHA-256 checksum") || box.calls() != "" || box.installed() {
		t.Fatalf("code=%d\n%s", code, out)
	}
}

func TestGetUsesAnInstalledGoOnlyWhenItIsNewEnough(t *testing.T) {
	t.Parallel()

	for version, enough := range map[string]bool{
		"go1.27.0": true, "go1.27.5-X:nodwarf5": true, "go1.27.5 X:nodwarf5": true, "go1.28": true, "go1.100.1": true, "go2.0.0": true,
		"go1.26.9": false, "go1.9": false, "go1.27rc1": false, "devel go1.28-abcdef": false, "": false,
	} {
		box := newGetSandbox(t)
		box.stub("go", "GO_VERSION='"+version+"'\n"+strings.ReplaceAll(fakeGo, "${GO_VERSION:-go1.27.5}", "$GO_VERSION"))
		box.offerGo("")
		out, code := box.run("--yes", "--no-setup")
		if code != 0 || strings.Contains(out, "downloading Go") == enough {
			t.Errorf("%q: code=%d\n%s", version, code, out)
		}
	}
}

func TestGetHandsAReleaseToTheInstallerOfItsTag(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	delete(box.answers, getSource+"refs/heads/main")
	box.answers[getLatest] = `{"tag_name": "v1.2.3", "body": "\"tag_name\": \"v9\""}`
	box.answers[getSource+"refs/tags/v1.2.3"] = box.sourceArchive(getCommit, fakeInstaller)
	want := "install.sh --bin-dir " + box.path("home/.local/bin") + " --version v1.2.3\n"
	// A release needs neither Go nor the memory for a build.
	box.write("proc/meminfo", "MemAvailable: 1000 kB\n")
	out, code := box.run("--yes")
	if calls := box.calls(); code != 0 || !strings.HasPrefix(calls, want) || !strings.Contains(out, "download release v1.2.3") {
		t.Errorf("latest: code=%d calls=%s\n%s", code, calls, out)
	}
	if out, code := box.run("--yes", "--version", "latest"); code != 0 || !strings.HasPrefix(box.calls(), want) {
		t.Errorf("latest by name: code=%d\n%s", code, out)
	}
	delete(box.answers, getLatest)
	out, code = box.run("--yes", "--version", "1.2.3")
	if calls := box.calls(); code != 0 || !strings.HasPrefix(calls, want) || !strings.Contains(out, "Ready:") {
		t.Errorf("chosen: code=%d calls=%s\n%s", code, calls, out)
	}
}

func TestGetBuildsAnotherReferenceOrALocalTree(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("go", fakeGo)
	box.answers[getSource+"refs/heads/feat/new"] = box.sourceArchive(getCommit, box.setup)
	if out, code := box.run("--yes", "--no-setup", "--ref", "feat/new"); code != 0 || !strings.Contains(out, "Version:  feat-new-1a2b3c4 ") {
		t.Errorf("branch: code=%d\n%s", code, out)
	}
	box.answers[getSource+getCommit] = box.sourceArchive(getCommit, box.setup)
	if out, code := box.run("--yes", "--no-setup", "--ref", getCommit); code != 0 || !strings.Contains(out, "-1a2b3c4 (commit 1a2b3c4") {
		t.Errorf("commit: code=%d\n%s", code, out)
	}

	clear(box.answers) // a local tree needs no network when Go is installed
	box.write("home/tree/go.mod", "module x\n\ngo 1.27.0\n")
	box.write("home/tree/deploy/install.sh", box.setup)
	if out, code := box.run("--yes", "--no-setup", "--source", "tree"); code != 0 || !strings.Contains(out, "Version:  local ") {
		t.Errorf("local: code=%d\n%s", code, out)
	}
	box.write("home/tree/.git/HEAD", "")
	box.stub("git", "echo "+getCommit)
	for range 2 { // files may have changed since the commit, so it is built every time
		box.calls()
		out, code := box.run("--yes", "--no-setup", "--source", "tree")
		if code != 0 || !strings.Contains(out, "Version:  local-1a2b3c4 ") || !strings.Contains(box.calls(), "go build") {
			t.Errorf("local with git: code=%d\n%s", code, out)
		}
	}
}

func TestGetFailsEarlyWithANextStep(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		prepare func(*getSandbox)
		args    []string
		want    []string
	}{
		"rate limit": {
			prepare: func(b *getSandbox) { b.answers[getLatest] = "status 403" },
			want:    []string{"api.github.com refuses", "--ref main"},
		},
		"no network": {
			prepare: func(b *getSandbox) { b.stub("curl", "echo 'curl: (6) no such host' >&2; printf 000; exit 6") },
			want:    []string{"no such host", "check the internet connection"},
		},
		"no such branch":  {args: []string{"--yes", "--ref", "nope"}, want: []string{"nope does not exist", "--ref"}},
		"no such release": {args: []string{"--yes", "--version", "v9.9.9"}, want: []string{"v9.9.9 does not exist", "--version"}},
		"old commit": {
			prepare: func(b *getSandbox) {
				b.answers[getSource+"old"] = b.sourceArchive(getCommit, "#!/bin/sh\n# knows --binary only\n")
			},
			args: []string{"--yes", "--ref", "old"}, want: []string{"old is not a YT2Aorg source tree", "older than this script", "newer"},
		},
		"other project": {
			prepare: func(b *getSandbox) {
				b.answers[getSource+"other"] = tarball(b.t, getCommit, map[string]string{"x/README.md": "hello"})
			},
			args: []string{"--yes", "--ref", "other"}, want: []string{"other is not a YT2Aorg source tree"},
		},
		"no home": {
			prepare: func(b *getSandbox) { b.env = []string{"HOME="} },
			want:    []string{"HOME is not set", "--bin-dir"},
		},
		"small disk": {
			prepare: func(b *getSandbox) { b.env = []string{"DISK=/dev/sda1 9000000 8900000 100000"} },
			want:    []string{"1500 MB of free disk space", "TMPDIR="},
		},
		"disk in memory": {
			prepare: func(b *getSandbox) { b.env = []string{"DISK=tmpfs 9000000 1 8000000"} },
			want:    []string{"1500 MB of free disk space"},
		},
		"little memory": {
			prepare: func(b *getSandbox) { b.write("proc/meminfo", "MemAvailable: 500000 kB\nSwapFree: 100000 kB\n") },
			want:    []string{"900 MB of free memory, and there are 58", "swap"},
		},
		"other processor": {
			prepare: func(b *getSandbox) {
				b.stub("uname", `case "$1" in -m) echo riscv64 ;; *) echo Linux ;; esac`)
			},
			want: []string{"Linux on riscv64 is not supported"},
		},
		"service without root": {args: []string{"--yes", "--service"}, want: []string{"sudo sh -s -- --yes --service"}},
		"service without a manager": {
			prepare: func(b *getSandbox) {
				b.stub("id", "echo 0")
				if err := os.RemoveAll(b.path("run")); err != nil {
					b.t.Fatal(err)
				}
			},
			args: []string{"--yes", "--service"}, want: []string{"no systemd or OpenRC", "yt2aorg serve"},
		},
		"two sources":    {args: []string{"--ref", "main", "--version", "v1.0.0"}, want: []string{"exclude each other"}},
		"strange name":   {args: []string{"--ref", "a/../../b"}, want: []string{"is not a version, branch, tag or commit"}},
		"option as name": {args: []string{"--ref", "-x"}, want: []string{"is not a version"}},
		"missing value":  {args: []string{"--ref"}, want: []string{"--ref needs a value"}},
		"wrong tree":     {args: []string{"--source", "."}, want: []string{"not a YT2Aorg source tree"}},
		"unknown option": {args: []string{"--fast"}, want: []string{"unknown option: --fast", "--help"}},
	} {
		box := newGetSandbox(t)
		box.hide("ffmpeg")
		box.stub("sudo", `echo "sudo $*" >>"$BOX/calls"`)
		box.stub("apt-get", `echo "apt-get $*" >>"$BOX/calls"`)
		if test.prepare != nil {
			test.prepare(box)
		}
		if test.args == nil {
			test.args = []string{"--yes"}
		}
		out, code := box.run(test.args...)
		if code != 1 || !strings.Contains(out, "What to do: ") || box.calls() != "" || box.installed() {
			t.Errorf("%s: code=%d\n%s", name, code, out)
		}
		assertInOrder(t, out, test.want...)
	}
}

// Everything a caller exports is visible to each program started from here.
func TestGetHidesKeysFromOtherPrograms(t *testing.T) {
	t.Parallel()

	const secret = "s3cret-marker"
	box := newGetSandbox(t)
	box.env = []string{"IA_ACCESS_KEY_ID=" + secret, "IA_SECRET_ACCESS_KEY=" + secret, "YT2AORG_TELEGRAM_TOKEN=" + secret}
	box.hide("ffmpeg")
	box.stub("id", `env >>"$BOX/calls"; echo 0`)
	box.stub("apt-get", `env >>"$BOX/calls"; echo "$*" >>"$BOX/calls"`)
	box.stub("go", `env >>"$BOX/calls"; echo "$*" >>"$BOX/calls"`+"\n"+fakeGo)
	out, code := box.run("--yes")
	calls := box.calls()
	if code != 0 || !strings.Contains(calls, "build") || !strings.Contains(calls, "install -y") {
		t.Fatalf("code=%d calls=%s\n%s", code, calls, out)
	}
	if strings.Contains(out+calls, secret) || !strings.Contains(out, "keys in your environment were not used here") {
		t.Errorf("a key is visible, or not mentioned:\n%s\n%s", calls, out)
	}
}

// Setup asks for keys, so it needs the terminal: stdin is the script itself.
func TestGetLetsSetupReadFromTheTerminal(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("go", fakeGo)
	box.write("tty", "y\n")
	box.answers[getSource+"refs/heads/main"] = box.sourceArchive(getCommit,
		strings.Replace(fakeInstaller, "\n", "\nread -r line\necho \"install.sh read $line\"\n", 1))
	if out, code := box.run(); code != 0 || !strings.Contains(out, "install.sh read y") {
		t.Errorf("code=%d\n%s", code, out)
	}
	if out, code := box.run("--yes"); code != 0 || !strings.Contains(out, "install.sh read \n") {
		t.Errorf("--yes: code=%d\n%s", code, out)
	}
}

func TestGetTreatsAnInstalledServiceAsPartOfTheProgram(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("id", "echo 0")
	box.stub("go", fakeGo)
	box.answers[getSource+"refs/heads/main"] = box.sourceArchive(getCommit, fakeInstaller)
	if out, code := box.run("--yes"); code != 0 || strings.Contains(box.calls(), "--service") {
		t.Fatalf("no service: code=%d\n%s", code, out)
	}
	box.write("etc/systemd/system/yt2aorg.service", "[Unit]\n")
	box.answers[getSource+"refs/heads/main"] = box.sourceArchive(strings.Repeat("f", 40), fakeInstaller)
	out, code := box.run("--yes")
	if calls := box.calls(); code != 0 || !strings.Contains(calls, "/yt2aorg --service\n") || !strings.Contains(calls, "--check --service\n") {
		t.Errorf("update: code=%d calls=%s\n%s", code, calls, out)
	}
	assertInOrder(t, out, "interrupts its downloads and live recordings", "systemctl status yt2aorg", "#commands-for-the-service")
	if strings.Contains(out, "archive --dry-run") {
		t.Errorf("root has no tools of its own to try:\n%s", out)
	}
	out, code = box.run("--yes", "--uninstall")
	if calls := box.calls(); code != 0 || !strings.Contains(calls, "--uninstall --service\n") || !strings.Contains(out, "stop and remove the yt2aorg service") {
		t.Errorf("uninstall: code=%d calls=%s\n%s", code, calls, out)
	}
}

func TestGetShowsTheWebInterfaceWhenThereIsOne(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("go", strings.Replace(fakeGo, "*) exit 1 ;;", "web) echo help ;;", 1))
	if out, code := box.run("--yes", "--no-setup"); code != 0 || !strings.Contains(out, "/bin/yt2aorg web login prints the link") {
		t.Errorf("code=%d\n%s", code, out)
	}
}

func TestGetStopsCleanlyInTheMiddleOfABuild(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("go", fakeGo)
	box.write("slow", "")
	cmd, out := box.command("--yes")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	box.waitFor("started")
	// Ctrl-C reaches the whole process group.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	box.assertNoLeftovers()
	if code := cmd.ProcessState.ExitCode(); code != 1 || !strings.Contains(out.String(), "error: stopped") || box.installed() {
		t.Errorf("code=%d\n%s", code, out)
	}
}

// Without a terminal, a lost SSH connection only shows as a closed output.
func TestGetStopsCleanlyWhenNobodyReadsItsOutput(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	box.stub("go", fakeGo)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd, _ := box.command("--yes")
	cmd.Stdout, cmd.Stderr = writer, writer
	if err := errors.Join(reader.Close(), cmd.Start(), writer.Close()); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil || box.installed() {
		t.Errorf("it went on: %v", err)
	}
	box.assertNoLeftovers()
}

// A lost connection can end the pipe anywhere, also right after "main".
func TestGetDoesNothingWhenItIsCutOff(t *testing.T) {
	t.Parallel()

	box := newGetSandbox(t)
	whole := strings.TrimRight(box.script, "\n")
	start := strings.LastIndex(whole, "\n{\n")
	if start < 0 || !strings.HasSuffix(whole, "\n}") {
		t.Fatal("the main call is not guarded by braces")
	}
	for end := start - 30; end < len(whole); end++ {
		box.script = whole[:end]
		if out, _ := box.run("--dry-run"); strings.Contains(out, "This is what it will do") {
			t.Fatalf("a script without its last %d bytes runs:\n%s", len(whole)-end, out)
		}
	}
}

func TestGetIsDocumented(t *testing.T) {
	t.Parallel()

	script, page := deployFile(t, "get.sh"), repositoryFile(t, "docs/deploy/install-script.md")
	_, usage, _ := strings.Cut(script, "[options]\n\n")
	usage, _, _ = strings.Cut(usage, "\nEOF\n")
	for line := range strings.SplitSeq(usage, "\n") {
		option := strings.Fields(line)[0]
		if !strings.Contains(script, "\t"+option+") ") && !strings.Contains(script, "\t"+option+" | ") {
			t.Errorf("--help names %s, which does not exist", option)
		}
		if !strings.Contains(page, "| `"+option) {
			t.Errorf("the documentation does not name %s", option)
		}
	}
	const command = "curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | "
	for _, name := range []string{"README.md", "docs/user/getting-started.md", "docs/deploy/install-script.md"} {
		if text := repositoryFile(t, name); !strings.Contains(text, command+"sh\n") || !strings.Contains(text, command+"sudo sh -s -- --service\n") {
			t.Errorf("%s does not show the installation command", name)
		}
	}
}

func TestGetIsPlainPOSIXShell(t *testing.T) {
	t.Parallel()

	script := deployFile(t, "get.sh")
	for _, shell := range [][]string{{"sh"}, {"dash"}, {"busybox", "sh"}, {"bash", "--posix"}, {"ksh"}} {
		if _, err := exec.LookPath(shell[0]); err != nil {
			continue
		}
		cmd := exec.CommandContext(t.Context(), shell[0], append(shell[1:], "-n")...) // #nosec G204 -- fixed test commands
		cmd.Stdin = strings.NewReader(script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%v: %v\n%s", shell, err, out)
		}
	}
}
