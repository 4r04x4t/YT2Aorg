//go:build !windows

package wire

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const (
	getCommit = "1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d"
	getSource = "/codeload.github.com/4r04x4t/YT2Aorg/tar.gz/"
	getLatest = "/api.github.com/repos/4r04x4t/YT2Aorg/releases/latest"
)

// fakeGo stands for the go command. Its build writes a yt2aorg that only knows
// its version, how to check itself and how to be set up.
const fakeGo = `echo "go $*" >>"$BOX/calls"
case "$1" in
env) echo "${GO_VERSION:-go1.27.5}" ;;
build)
	env >"$BOX/build-env"
	[ ! -e "$BOX/slow" ] || { : >"$BOX/started"; sleep 30; }
	while [ $# -gt 1 ]; do
		case "$1" in -ldflags) flags=$2 ;; -o) out=$2 ;; esac
		shift
	done
	version=${flags##*buildinfo.version=} commit=${flags##*buildinfo.commit=}
	cat >"$out" <<END
#!/bin/sh
case "\$1" in
version) echo "yt2aorg ${version%% *} (commit ${commit%% *}, built today)" ;;
check)
	[ -n "\$HOME" ] || { echo "Error: HOME is not defined" >&2; exit 1; }
	[ ! -e "$BOX/ready" ] || { echo "[ok  ] all"; exit 0; }
	printf '[ok  ] yt-dlp   2026.12.01\n[FAIL] Internet Archive keys  not configured\n       fix: run setup\n\nSomething is missing.\n'; exit 3 ;;
setup)
	[ -z "\$YT2AORG_HOME" ] || { mkdir -p "\$YT2AORG_HOME/bin" && : >"\$YT2AORG_HOME/bin/yt-dlp"; }
	echo "setup \$*"; [ -n "\$2" ] || { read -r line; echo "read \$line"; } ;;
*) exit 1 ;;
esac
END
	[ ! -e "$BOX/broken" ] || printf '#!/bin/sh\necho "cannot run here" >&2\nexit 1\n' >"$out"
	chmod 0755 "$out"
	;;
esac`

// fakeInstaller stands for install.sh where only the hand-over matters.
const fakeInstaller = `#!/bin/sh
echo "install.sh $*" >>"$BOX/calls"
case "$*" in
*--check*) echo "all is well" ;;
*--uninstall*) ;;
*) mkdir -p "$2" && printf '#!/bin/sh\necho "yt2aorg 1.2.3 (commit abc, built today)"\n' >"$2/yt2aorg" && chmod 0755 "$2/yt2aorg" ;;
esac
`

// getSandbox is a private computer for get.sh: its own root directory, a PATH
// with stub commands and a few harmless real ones, and loopback stand-ins for
// GitHub and go.dev. Nothing outside root is used or changed.
type getSandbox struct {
	t      *testing.T
	root   string
	url    string // of the loopback server, in place of https://
	script string // get.sh, and below the install.sh that it gets
	setup  string
	env    []string
	// answers maps "/host/path" to a body; a missing entry is a 404 and a
	// body like "status 403" is that error.
	answers map[string]string
}

func newGetSandbox(t *testing.T) *getSandbox {
	t.Helper()
	// Shells name a directory without symbolic links, and on macOS the temporary
	// directory is behind one.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	box := &getSandbox{t: t, root: root, answers: map[string]string{}}
	for _, dir := range []string{"stub", "real", "home", "tmp", "etc/ssl/certs", "run/systemd/system", "proc"} {
		if err := os.MkdirAll(box.path(dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{
		"sh", "env", "awk", "sed", "grep", "head", "tail", "tr", "mktemp", "mkdir", "chmod", "rm", "mv", "cp", "cat",
		"ls", "dirname", "date", "tar", "gzip", "curl", "sha256sum", "shasum", "sha256", "sleep", "find", "cmp",
	} {
		if real, err := exec.LookPath(name); err == nil {
			if err := os.Symlink(real, box.path("real/"+name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	box.write("etc/ssl/certs/ca.pem", "a certificate")
	box.write("proc/meminfo", "MemTotal: 9000000 kB\nMemAvailable: 4000000 kB\nSwapFree: 0 kB\n")
	box.stub("uname", `case "$1" in -m) echo x86_64 ;; *) echo Linux ;; esac`)
	box.stub("id", "echo 1000")
	box.stub("df", `echo "Filesystem 1024-blocks Used Available Capacity Mounted on"; echo "${DISK:-/dev/sda1 9000000 1 8000000} 1% /"`)
	box.stub("ffmpeg", ":")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, found := box.answers[r.URL.RequestURI()]
		status := http.StatusOK
		if _, err := fmt.Sscanf(body, "status %d", &status); !found || err == nil {
			if !found {
				status = http.StatusNotFound
			}
			body = ""
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	box.url = server.URL + "/"

	inside := strings.NewReplacer(
		"https://", box.url, "'=https'", "'=http'",
		// A terminal with an answer waiting; without the file there is none.
		">/dev/tty", ">&2", "</dev/tty", `<"$BOX/tty"`,
		"/etc/", box.root+"/etc/", "/var/", box.root+"/var/", "/run/", box.root+"/run/",
		"/proc/", box.root+"/proc/", "/usr/local", box.root+"/usr/local",
		":-/tmp}", ":-"+box.root+"/tmp}", `}" /tmp; do`, `}"; do`,
	)
	box.script, box.setup = inside.Replace(deployFile(t, "get.sh")), inside.Replace(deployFile(t, "install.sh"))
	box.answers[getSource+"refs/heads/main"] = box.sourceArchive(getCommit, box.setup)
	return box
}

func (b *getSandbox) path(name string) string { return filepath.Join(b.root, filepath.FromSlash(name)) }

func (b *getSandbox) write(name, content string) {
	b.t.Helper()
	if err := os.MkdirAll(filepath.Dir(b.path(name)), 0o700); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(b.path(name), []byte(content), 0o600); err != nil { // #nosec G703 -- in the folder of this test
		b.t.Fatal(err)
	}
}

// stub adds a command. A shell writes the file, see runShell.
func (b *getSandbox) stub(name, body string) {
	b.t.Helper()
	cmd := exec.CommandContext(b.t.Context(), "sh", "-c", `cat >"$1" && chmod 0700 "$1"`, "sh", b.path("stub/"+name)) // #nosec G204 -- fixed test command
	cmd.Stdin = strings.NewReader("#!/bin/sh\n" + body + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		b.t.Fatalf("stub %s: %v\n%s", name, err, out)
	}
}

func (b *getSandbox) hide(name string) {
	b.t.Helper()
	for _, dir := range []string{"stub/", "real/"} {
		if err := os.Remove(b.path(dir + name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			b.t.Fatal(err)
		}
	}
}

// moveAway takes a file out of the sandbox; a stub can bring it back.
func (b *getSandbox) moveAway(name string) {
	b.t.Helper()
	if err := os.MkdirAll(b.path("away"), 0o700); err != nil {
		b.t.Fatal(err)
	}
	if err := os.Rename(b.path(name), b.path("away/"+filepath.Base(name))); err != nil {
		b.t.Fatal(err)
	}
}

// command prepares get.sh as in "curl ... | sh -s -- args", without a terminal
// and in a process group of its own.
func (b *getSandbox) command(args ...string) (*exec.Cmd, *bytes.Buffer) {
	b.t.Helper()
	cmd := exec.CommandContext(b.t.Context(), "sh", append([]string{"-s", "--"}, args...)...) // #nosec G204 -- fixed test arguments
	cmd.Stdin = strings.NewReader(b.script)
	cmd.Dir = b.path("home")
	cmd.Env = append([]string{
		"PATH=" + b.path("stub") + ":" + b.path("real"), "HOME=" + b.path("home"), "TMPDIR=" + b.path("tmp"), "BOX=" + b.root,
	}, b.env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	return cmd, &out
}

// run returns the output and the exit status, and fails the test when get.sh
// leaves anything in its temporary directory.
func (b *getSandbox) run(args ...string) (string, int) {
	b.t.Helper()
	cmd, out := b.command(args...)
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		b.t.Fatal(err)
	}
	b.assertNoLeftovers()
	return out.String(), cmd.ProcessState.ExitCode()
}

func (b *getSandbox) assertNoLeftovers() {
	b.t.Helper()
	entries, err := os.ReadDir(b.path("tmp"))
	if err != nil || len(entries) != 0 {
		b.t.Errorf("left in the temporary directory: %v %v", entries, err)
	}
}

// calls returns what the stubs recorded since the last call.
func (b *getSandbox) calls() string {
	b.t.Helper()
	data, err := os.ReadFile(b.path("calls"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		b.t.Fatal(err)
	}
	b.write("calls", "")
	return string(data)
}

func (b *getSandbox) installed() bool {
	_, err := os.Stat(b.path("home/.local/bin/yt2aorg"))
	return err == nil
}

// sourceArchive is a source archive as GitHub makes them with git archive.
func (b *getSandbox) sourceArchive(commit, installer string) string {
	b.t.Helper()
	return tarball(b.t, commit, map[string]string{
		"YT2Aorg-x/go.mod":                         "module github.com/4r04x4t/YT2Aorg\n\ngo 1.27.0\n",
		"YT2Aorg-x/deploy/install.sh":              installer,
		"YT2Aorg-x/deploy/systemd/yt2aorg.service": deployFile(b.t, "systemd/yt2aorg.service"),
	})
}

// offerGo makes go.dev offer a toolchain, by default with its true checksum.
func (b *getSandbox) offerGo(checksum string) {
	b.t.Helper()
	archive := tarball(b.t, "", map[string]string{"go/bin/go": "#!/bin/sh\n" + fakeGo + "\n"})
	if checksum == "" {
		sum := sha256.Sum256([]byte(archive))
		checksum = hex.EncodeToString(sum[:])
	}
	entry := func(file, sum string) string {
		return fmt.Sprintf("   {\n    \"filename\": %q,\n    \"os\": \"linux\",\n    \"sha256\": %q,\n    \"size\": 7\n   }", file, sum)
	}
	b.answers["/go.dev/dl/?mode=json"] = "[\n {\n  \"version\": \"go1.27.6\",\n  \"files\": [\n" + strings.Join([]string{
		entry("go1.27.6.src.tar.gz", "wrong-1"), entry("go1.27.6.linux-arm64.tar.gz", "wrong-2"),
		entry("go1.27.6.linux-amd64.tar.gz", checksum), entry("go1.26.9.linux-amd64.tar.gz", "wrong-3"),
	}, ",\n") + "\n  ]\n }\n]\n"
	b.answers["/go.dev/dl/go1.27.6.linux-amd64.tar.gz"] = archive
}

func tarball(t *testing.T, commit string, files map[string]string) string {
	t.Helper()
	var out bytes.Buffer
	compressed := gzip.NewWriter(&out)
	archive := tar.NewWriter(compressed)
	add := func(header *tar.Header, content string) {
		if err := archive.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if commit != "" {
		add(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": commit}}, "")
	}
	for name, content := range files {
		add(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o755, Size: int64(len(content))}, content)
	}
	if err := errors.Join(archive.Close(), compressed.Close()); err != nil {
		t.Fatal(err)
	}
	return out.String()
}
