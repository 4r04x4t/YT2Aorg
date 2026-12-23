package wire

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallerKeepsTheOldProgramWhenTheNewOneDoesNotStart(t *testing.T) {
	t.Parallel()

	bin := t.TempDir()
	build, target := filepath.Join(t.TempDir(), "yt2aorg"), filepath.Join(bin, "yt2aorg")
	for path, content := range map[string]string{build: "#!/bin/sh\necho wrong processor >&2\nexit 1\n", target: "the old one"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, code := runShell(t, deployFile(t, "install.sh"), nil, "--binary", build, "--bin-dir", bin, "--no-setup")
	if code != 1 {
		t.Errorf("code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "wrong processor", "does not start on this computer")
	data, err := os.ReadFile(target) // #nosec G304 -- fixed test path
	entries, listErr := os.ReadDir(bin)
	if err != nil || listErr != nil || string(data) != "the old one" || len(entries) != 1 {
		t.Errorf("the old program is gone: %q %v %v %v", data, entries, err, listErr)
	}
}

// Service managers report a started service even when the server ends at once,
// and start it again after 10 seconds.
func TestInstallerWatchesTheStartedServer(t *testing.T) {
	t.Parallel()

	const report = "\nservice_home=/srv/home setup_state=finished\nreport_service 'test service'"
	for name, test := range map[string]struct {
		body string
		code int
		want []string
	}{
		"runs":        {body: "server_runs() { :; }", want: []string{"installed and started test service"}},
		"starts late": {body: `server_runs() { looks=$((${looks:-0} + 1)); [ "$looks" -gt 2 ]; }`, want: []string{"installed and started test service"}},
		"stops": {
			body: "server_runs() { false; }\nrun_program() { :; }\nserver_log() { echo last words; }",
			code: 1, want: []string{"last words", "installed test service, but the server stops", "#commands-for-the-service"},
		},
		"stops after 10 seconds": {
			body: `server_runs() { looks=$((${looks:-0} + 1)); [ "$looks" -lt 10 ]; }` + "\nrun_program() { :; }\nserver_log() { :; }",
			code: 1, want: []string{"the server stops"},
		},
		"not configured": {
			body: "server_runs() { false; }\nrun_program() { printf '[ok  ] yt-dlp\\n[FAIL] config file: line 1\\n'; return 3; }",
			want: []string{"setup is not finished:\n[FAIL] config file: line 1\n", "finish its setup in a terminal"},
		},
	} {
		out, code := installerCall(t, "linux", test.body+report, nil)
		if code != test.code || (len(test.want) != 1 && strings.Contains(out, "installed and started")) {
			t.Errorf("%s: code=%d\n%s", name, code, out)
		}
		assertInOrder(t, out, test.want...)
	}
}

// supervise-daemon, daemon(8) and launchd count as started while they wait to
// start a crashed server again, so only the server's own process tells.
func TestInstallerLooksForTheServerProcess(t *testing.T) {
	t.Parallel()

	stubs := map[string]string{"pgrep": `printf '[%s]' "$@" >&2`, "systemctl": `echo "systemctl $*" >&2`}
	for goos, want := range map[string]string{
		"freebsd": `[-xf][/opt/c\+\+ \(x\)/yt2aorg serve]`,
		"linux":   "systemctl is-active --quiet yt2aorg.service",
	} {
		// installerCall replaces server_runs, so this puts the original back.
		_, original, _ := strings.Cut(deployFile(t, "install.sh"), "\nserver_runs() {")
		original, _, _ = strings.Cut(original, "\n}\n")
		body := "server_runs() {" + original + "\n}\nhas_systemd() { :; }\nbin_dir='/opt/c++ (x)'\nserver_runs"
		if out, code := installerCall(t, goos, body, stubs); code != 0 || !strings.Contains(out, want) {
			t.Errorf("%s: code=%d, want %q in\n%s", goos, code, want, out)
		}
	}
}

func TestInstallerCheckSeesAStoppedServer(t *testing.T) {
	t.Parallel()

	out, code := installerCall(t, "linux", `bin_dir=$HOME
check_service_support() { :; }
run_program() { echo all is well; }
server_runs() { false; }
check_installation`, map[string]string{"uname": "echo Linux"})
	if code != 1 || !strings.Contains(out, "the server does not run") {
		t.Errorf("code=%d\n%s", code, out)
	}
}
