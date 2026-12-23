package wire

import (
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// repositoryFile reads one file; Git may check it out with CRLF on Windows.
func repositoryFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name))) // #nosec G304 -- fixed repository files
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func deployFile(t *testing.T, name string) string {
	t.Helper()
	return repositoryFile(t, "deploy/"+name)
}

func skipWithoutShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("install.sh supports Linux, macOS and FreeBSD only")
	}
}

// runShell runs a script with stub commands first on the PATH, so tests see
// what the installer would do without touching the system. The shell itself
// writes the stubs: a parallel test that starts a process could otherwise
// still hold the new file open and make it "text file busy".
func runShell(t *testing.T, script string, stubs map[string]string, args ...string) (string, int) {
	t.Helper()
	skipWithoutShell(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "script.sh")
	var prelude strings.Builder
	for name, body := range stubs {
		stub := `"$HOME/` + name + `"`
		prelude.WriteString("cat >" + stub + " <<'END_OF_STUB'\n#!/bin/sh\n" + body + "\nEND_OF_STUB\nchmod 0700 " + stub + "\n")
	}
	if err := os.WriteFile(path, []byte(prelude.String()+script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sh", append([]string{path}, args...)...) // #nosec G204 -- fixed test script
	cmd.Env = []string{"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir}
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

// installerCall runs body with the functions of install.sh loaded, for a
// service installed as root on goos. Commands that change the system are
// replaced; a body or a stub may replace more.
func installerCall(t *testing.T, goos, body string, stubs map[string]string) (string, int) {
	t.Helper()
	script := deployFile(t, "install.sh")
	functions, ok := strings.CutSuffix(strings.TrimSpace(script), `main "$@"`)
	if !ok {
		t.Fatal("install.sh does not end with its main call")
	}
	all := map[string]string{"id": "echo 0", "sleep": ":"}
	for name, stub := range stubs {
		all[name] = stub
	}
	return runShell(t, functions+`
mkdir() { :; }
chown() { echo "chown $*"; }
chmod() { :; }
ensure_yt2aorg_user() { :; }
render_service() { echo "render $2"; }
server_runs() { :; }
install_service=1 bin_dir=/opt/bin os=`+goos+` service_files=/nowhere
`+body, all)
}

func assertInOrder(t *testing.T, out string, wanted ...string) {
	t.Helper()
	rest := out
	for _, want := range wanted {
		_, after, found := strings.Cut(rest, want)
		if !found {
			t.Fatalf("missing or out of order: %q\n%s", want, out)
		}
		rest = after
	}
}

func TestInstallerNamesASourceBuildWhenNoReleaseExists(t *testing.T) {
	t.Parallel()

	// curl prints the status of the answer and exits with 22; wget is never reached.
	noRelease := map[string]string{"curl": "printf 404; exit 22"}
	for name, args := range map[string][]string{
		"latest":         nil,
		"tag, no assets": {"--version", "v0.1.0"},
	} {
		out, code := runShell(t, deployFile(t, "install.sh"), noRelease,
			append(args, "--bin-dir", filepath.Join(t.TempDir(), "bin"), "--no-setup")...)
		if code != 3 || !strings.Contains(out, "go install github.com/4r04x4t/YT2Aorg/cmd/yt2aorg@main") ||
			!strings.Contains(out, "deploy/install.sh --binary bin/yt2aorg --service") {
			t.Errorf("%s: code=%d\n%s", name, code, out)
		}
	}
	if powershell := deployFile(t, "install.ps1"); !strings.Contains(powershell, "go install github.com/$Repo/cmd/$Name@main") {
		t.Error("install.ps1 does not name a source build")
	}
}

// Callers such as the Colab notebook build the unreleased source on status 3,
// so a release that only could not be fetched must end with status 1.
func TestInstallerDoesNotMistakeAFailedDownloadForAMissingRelease(t *testing.T) {
	t.Parallel()

	const refused, offline = "printf 403; exit 22", "printf 000; exit 6"
	const latestOnly = `for url; do :; done
case "$url" in */releases/latest) ;; *) printf 200; exit 56 ;; esac
while [ "$1" != -o ]; do shift; done
echo '{"tag_name": "v1.0.0"}' >"$2"; printf 200`
	for name, test := range map[string]struct {
		curl string
		args []string
	}{
		"rate limit":               {curl: refused},
		"no network":               {curl: offline},
		"rate limit, tag":          {curl: refused, args: []string{"--version", "v1.0.0"}},
		"connection lost, release": {curl: latestOnly},
	} {
		out, code := runShell(t, deployFile(t, "install.sh"), map[string]string{"curl": test.curl},
			append(test.args, "--bin-dir", filepath.Join(t.TempDir(), "bin"), "--no-setup")...)
		if code != 1 || !strings.Contains(out, "try again later") || strings.Contains(out, "go install") {
			t.Errorf("%s: code=%d\n%s", name, code, out)
		}
	}
}

func TestInstallerTellsAMissingFileFromOtherErrors(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file":
			_, _ = w.Write([]byte("content"))
		case "/moved":
			http.Redirect(w, r, "/missing", http.StatusFound)
		case "/refused":
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	const fetch = `
tmp_dir=$(mktemp -d)
for path in file missing moved refused; do
	status=0
	fetch "$1/$path" "$tmp_dir/out" 2>/dev/null || status=$?
	echo "$path $status $(cat "$tmp_dir/out")"
	: >"$tmp_dir/out"
done`
	functions, _, _ := strings.Cut(deployFile(t, "install.sh"), "\nmain \"$@\"")
	const want = "file 0 content\nmissing 4 \nmoved 4 \nrefused 1 \n"
	for _, tool := range []string{"curl", "wget"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Logf("%s is not installed", tool)
			continue
		}
		only := "\ncommand() { [ \"$2\" = " + tool + " ]; }\n"
		if out, code := runShell(t, functions+only+fetch, nil, server.URL); code != 0 || out != want {
			t.Errorf("%s: code=%d\n%s", tool, code, out)
		}
	}
	// BusyBox, the wget of Alpine, words the answer differently.
	busybox := map[string]string{"wget": `echo "wget: server returned error: HTTP/1.1 404 Not Found" >&2; exit 1`}
	out, code := runShell(t, functions+`
command() { [ "$2" = wget ]; }
tmp_dir=$(mktemp -d)
fetch "$1/missing" "$tmp_dir/out"`, busybox, server.URL)
	if code != 4 {
		t.Errorf("BusyBox: code=%d\n%s", code, out)
	}
}

func TestInstallerInstallsALocalBuild(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	build, bin := filepath.Join(dir, "yt2aorg"), filepath.Join(dir, "bin")
	if err := os.WriteFile(build, []byte("#!/bin/sh\necho \"fake yt2aorg $*\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	installer := deployFile(t, "install.sh")
	offline := map[string]string{"curl": "echo network used; exit 1", "wget": "echo network used; exit 1"}

	out, code := runShell(t, installer, offline, "--binary", build, "--bin-dir", bin, "--no-setup")
	if code != 0 || !strings.Contains(out, "installed fake yt2aorg version") || strings.Contains(out, "network used") {
		t.Fatalf("install: code=%d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(bin, "yt2aorg")); err != nil {
		t.Fatal(err)
	}
	if out, code := runShell(t, installer, offline, "--binary", filepath.Join(dir, "none"), "--bin-dir", bin); code != 1 ||
		!strings.Contains(out, "go build -o bin/yt2aorg ./cmd/yt2aorg") {
		t.Fatalf("missing build: code=%d\n%s", code, out)
	}
	if out, code := runShell(t, installer, offline, "--binary", build, "--version", "v1.0.0", "--bin-dir", bin); code != 1 {
		t.Fatalf("build and release together: code=%d\n%s", code, out)
	}
}

// An interrupted installation must not go on without its temporary files.
func TestInstallerStopsWhenInterrupted(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	build := filepath.Join(dir, "yt2aorg")
	if err := os.WriteFile(build, []byte("#!/bin/sh\n[ \"$*\" != 'setup --non-interactive --skip-keys' ] || kill -INT $PPID\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, code := runShell(t, deployFile(t, "install.sh"), nil, "--binary", build, "--bin-dir", filepath.Join(dir, "bin"))
	if code != 130 {
		t.Fatalf("code=%d\n%s", code, out)
	}
}

func TestInstallerChecksAnInstallation(t *testing.T) {
	t.Parallel()

	program := map[string]string{"yt2aorg": `[ "$*" = check ] && echo "result $RESULT" && exit "$RESULT"`}
	const plain = "\ninstall_service=0 bin_dir=$HOME; check_installation"
	if out, code := installerCall(t, "linux", "export RESULT=0"+plain, program); code != 0 || out != "result 0\n" {
		t.Errorf("ready: code=%d\n%s", code, out)
	}
	if out, code := installerCall(t, "linux", "export RESULT=3"+plain, program); code != 3 || !strings.Contains(out, "/yt2aorg setup") {
		t.Errorf("incomplete: code=%d\n%s", code, out)
	}

	// The service has its own account, keys and tools.
	runuser := map[string]string{"uname": "echo Linux", "runuser": `for a; do printf ' [%s]' "$a"; done; echo; exit 3`}
	out, code := installerCall(t, "linux", "bin_dir=$HOME; check_service_support() { :; }; check_installation", runuser)
	if code != 3 {
		t.Errorf("service: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "[-u] [yt2aorg]", "YT2AORG_HOME='/var/lib/yt2aorg'", "/yt2aorg' check]", "(as root)", "runuser -u yt2aorg", "/yt2aorg' setup\"")
}

func TestInstallerChecksServiceSupportBeforeItChangesAnything(t *testing.T) {
	t.Parallel()

	bin := filepath.Join(t.TempDir(), "bin")
	out, code := runShell(t, deployFile(t, "install.sh"),
		map[string]string{"uname": "echo Linux", "id": "echo 1000", "curl": "echo network used; exit 22"},
		"--service", "--bin-dir", bin)
	if code != 1 || !strings.Contains(out, "sudo") || strings.Contains(out, "network used") {
		t.Fatalf("code=%d\n%s", code, out)
	}
}

func TestInstallerRestartsTheServiceOnUpgrade(t *testing.T) {
	t.Parallel()

	echo := func(names ...string) map[string]string {
		stubs := map[string]string{}
		for _, name := range names {
			stubs[name] = `echo "` + name + ` $*"`
		}
		return stubs
	}
	const install = "\nsetup_state=finished; prepare_service_home; install_unix_service"

	// "enable --now" does nothing for a unit that already runs the old binary.
	out, code := installerCall(t, "linux", "has_systemd() { :; }"+install, echo("systemctl"))
	if code != 0 {
		t.Fatalf("systemd: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "render /etc/systemd/system/yt2aorg.service", "systemctl daemon-reload",
		"systemctl enable yt2aorg.service", "systemctl restart yt2aorg.service", "installed and started")

	out, code = installerCall(t, "linux", "has_systemd() { return 1; }"+install, echo("rc-update", "rc-service"))
	if code != 0 {
		t.Fatalf("OpenRC: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "render /etc/init.d/yt2aorg", "rc-update add yt2aorg default",
		"rc-service yt2aorg restart", "installed and started")

	out, code = installerCall(t, "freebsd", install, echo("service", "sysrc"))
	if code != 0 {
		t.Fatalf("FreeBSD: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "render /usr/local/etc/rc.d/yt2aorg",
		"render /usr/local/etc/newsyslog.conf.d/yt2aorg.conf", "service yt2aorg start", "installed and started")

	// launchd refuses to load the agent until the old server is gone.
	launchctl := map[string]string{"id": "echo 501", "sleep": ":", "launchctl": `echo "launchctl $1" >>"$HOME/calls"
if [ "$1" = print ]; then [ ! -e "$HOME/stopped" ] || exit 1; : >"$HOME/stopped"; fi`}
	out, code = installerCall(t, "darwin", "touch() { :; }"+install+`; cat "$HOME/calls"`, launchctl)
	if code != 0 {
		t.Fatalf("launchd: code=%d\n%s", code, out)
	}
	assertInOrder(t, out, "render ", "installed and started",
		"launchctl bootout\nlaunchctl print\nlaunchctl print\nlaunchctl bootstrap\n")
}

// A service account that was taken over must gain nothing when root upgrades.
func TestInstallerDoesNotChangeOwnersInsideTheServiceHome(t *testing.T) {
	t.Parallel()

	installer := deployFile(t, "install.sh")
	for _, line := range strings.Split(installer, "\n") {
		code, _, _ := strings.Cut(line, "#")
		if strings.Contains(code, "chown") && (strings.Contains(code, "-R") || strings.Contains(code, "--recursive")) {
			t.Errorf("recursive chown follows hard links the service account planted: %s", line)
		}
	}
	out, code := installerCall(t, "linux", `service_home=/srv/home
find() { printf '%s\n' /srv/home/telegram-token; }
report_foreign_files`, nil)
	if code != 0 || !strings.Contains(out, "/srv/home/telegram-token") || !strings.Contains(out, "chown -h yt2aorg:yt2aorg") {
		t.Fatalf("code=%d\n%s", code, out)
	}
}

func TestInstallerRunsSetupAsTheServiceAccount(t *testing.T) {
	t.Parallel()

	// The stub stands for the account switch: it shows its arguments and then
	// fails like a setup that lacks keys.
	const show = `printf '%s' "${0##*/}"; for a; do printf ' [%s]' "$a"; done; echo; exit 3`
	for _, test := range []struct {
		name, goos string
		stubs      map[string]string
		want       string
	}{
		// daemon(8) would detach setup from the terminal and always succeed.
		{"FreeBSD", "freebsd", map[string]string{"su": show, "daemon": "echo daemon used", "runuser": "echo runuser used"},
			"su [-m] [yt2aorg] [-c] [cd / && env HOME='/var/db/yt2aorg' YT2AORG_HOME='/var/db/yt2aorg'"},
		{"Linux", "linux", map[string]string{"runuser": show},
			"runuser [-u] [yt2aorg] [--] [/bin/sh] [-c] [cd / && env HOME='/var/lib/yt2aorg' YT2AORG_HOME='/var/lib/yt2aorg'"},
	} {
		out, code := installerCall(t, test.goos, `mkdir() { :; }
setup_available() { :; }
server_runs() { false; }
prepare_service_home
run_setup_command </dev/null
report_service "test service"`, test.stubs)
		if code != 0 || !strings.Contains(out, test.want) || strings.Contains(out, " used") {
			t.Errorf("%s: code=%d\n%s", test.name, code, out)
			continue
		}
		if !strings.Contains(out, "'/opt/bin/yt2aorg' setup --non-interactive --skip-keys]") ||
			!strings.Contains(out, ":/usr/local/bin:") {
			t.Errorf("%s: wrong setup command\n%s", test.name, out)
		}
		// An unfinished setup must not be reported as a running server.
		if strings.Contains(out, "installed and started") || !strings.Contains(out, "setup is not finished") {
			t.Errorf("%s: wrong result\n%s", test.name, out)
		}
	}
}

func TestFreeBSDServiceSupervisesTheServerSafely(t *testing.T) {
	t.Parallel()

	script := deployFile(t, "freebsd/yt2aorg")
	for old, stub := range map[string]string{
		". /etc/rc.subr": `load_rc_config() { :; }
run_rc_command() { echo "stop signals as: [${yt2aorg_user-}]"; echo "tracks: $command $pidfile"; "$start_cmd"; }`,
		"/usr/sbin/daemon -": "show_daemon -",
		"install -d":         ": install -d",
	} {
		if !strings.Contains(script, old) {
			t.Fatalf("the rc.d script no longer contains %q", old)
		}
		script = strings.ReplaceAll(script, old, stub)
	}
	out, code := runShell(t, `show_daemon() { printf 'daemon'; for a; do printf ' [%s]' "$a"; done; echo; }
`+script, nil, "start")
	if code != 0 {
		t.Fatalf("code=%d\n%s", code, out)
	}
	for _, want := range []string{
		"stop signals as: []", // root's supervisor cannot be signalled as yt2aorg
		"tracks: /usr/sbin/daemon /var/run/yt2aorg.pid",
		"[-P] [/var/run/yt2aorg.pid]", "[-r] [-R] [10]", "[-u] [yt2aorg]",
		"[-o] [/var/log/yt2aorg.log]", // not in the directory the account owns
		":/usr/local/bin]",            // python3, ffmpeg and Deno
		"[YT2AORG_HOME=/var/db/yt2aorg]", "[serve]",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if rotation := deployFile(t, "freebsd/newsyslog.conf"); !strings.Contains(rotation, "/var/log/yt2aorg.log") ||
		!strings.Contains(rotation, "/var/run/yt2aorg.pid") {
		t.Errorf("log rotation does not match the service:\n%s", rotation)
	}
}

// supervise-daemon gives up after a number of restarts unless it is told not
// to. Setup may be finished much later than that.
func TestOpenRCServiceIsRestartedWithoutLimit(t *testing.T) {
	t.Parallel()

	if script := deployFile(t, "openrc/yt2aorg"); !strings.Contains(script, "\nrespawn_max=\"0\"\n") {
		t.Errorf("the OpenRC service limits its restarts:\n%s", script)
	}
}

func TestLaunchAgentFindsHomebrewTools(t *testing.T) {
	t.Parallel()

	plist := deployFile(t, "launchd/org.yt2aorg.server.plist")
	if err := xml.Unmarshal([]byte(plist), new(struct{})); err != nil {
		t.Fatalf("invalid plist: %v", err)
	}
	_, value, found := strings.Cut(plist, "<key>PATH</key>")
	_, value, _ = strings.Cut(value, "<string>")
	path, _, _ := strings.Cut(value, "</string>")
	if !found || !strings.Contains(path, "/opt/homebrew/bin") || !strings.Contains(path, "/usr/local/bin") {
		t.Fatalf("PATH = %q", path)
	}
	if !strings.Contains(deployFile(t, "install.sh"), path) {
		t.Fatalf("install.sh runs setup with another PATH than the agent's %q", path)
	}
}

func TestReleaseArchiveHoldsEveryServiceFile(t *testing.T) {
	t.Parallel()

	config, installer := repositoryFile(t, ".goreleaser.yaml"), deployFile(t, "install.sh")
	for _, file := range []string{
		"systemd/yt2aorg.service", "openrc/yt2aorg", "freebsd/yt2aorg",
		"freebsd/newsyslog.conf", "launchd/org.yt2aorg.server.plist",
	} {
		_ = deployFile(t, file)
		if !strings.Contains(config, "- deploy/"+file+"\n") || !strings.Contains(installer, "deploy/"+file) {
			t.Errorf("%s is not shipped and unpacked", file)
		}
	}
}

func TestColabNotebookBuildsFromSourceWithoutARelease(t *testing.T) {
	t.Parallel()

	var notebook struct {
		Cells []struct {
			ID     string   `json:"id"`
			Source []string `json:"source"`
		} `json:"cells"`
	}
	if err := json.Unmarshal([]byte(deployFile(t, "colab/YT2Aorg.ipynb")), &notebook); err != nil {
		t.Fatal(err)
	}
	for _, cell := range notebook.Cells {
		if cell.ID != "cell1" {
			continue
		}
		assertInOrder(t, strings.Join(cell.Source, ""), "def build_from_source():",
			"cmd/yt2aorg@main", "install.sh", "if installed.returncode == 3:", "build_from_source()")
		return
	}
	t.Fatal("the install cell is missing")
}
