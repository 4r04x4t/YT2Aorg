//go:build journeys && linux

// Package journeys runs the unmodified yt2aorg program the way a person uses
// it, with the real yt-dlp and ffmpeg, against copies of archive.org, YouTube
// and Telegram that live on the loopback interface. See README.md.
package journeys

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Environment variables of the test itself. Only binaryEnv is for people.
const (
	// binaryEnv names a yt2aorg program to test instead of building one.
	binaryEnv = "YT2AORG_JOURNEYS_BINARY"
	// sourceEnv names the source tree whose installer and notebooks are tested,
	// instead of the one of this package.
	sourceEnv = "YT2AORG_JOURNEYS_SOURCE"
	// colabBuildEnv names a folder that `make colab` has made. Its notebooks and its
	// program are then tested.
	colabBuildEnv = "YT2AORG_JOURNEYS_COLAB"
	// jupyterEnv names a Python with the package ipykernel, for the notebooks.
	jupyterEnv = "YT2AORG_JOURNEYS_JUPYTER"
	// kitEnv names the directory with the program and the media files.
	kitEnv = "YT2AORG_JOURNEYS_KIT"
	// skipEnv holds the reason why no journey can run here.
	skipEnv = "YT2AORG_JOURNEYS_SKIP"
	// sandboxEnv names the directory of one journey; it is set only inside the
	// sandbox.
	sandboxEnv = "YT2AORG_JOURNEYS_SANDBOX"
	// defectDir holds an empty file for every known defect, inside the kit.
	defectDir = "defects"
	// deployDir holds the installer and the notebooks, inside the kit.
	deployDir = "deploy"
	// jupyterFile names the Python that runs notebooks, inside the kit. It is
	// missing when there is none.
	jupyterFile = "jupyter"
)

func TestMain(m *testing.M) { os.Exit(runMain(m)) }

func runMain(m *testing.M) int {
	flag.Parse()
	if dir := os.Getenv(sandboxEnv); dir != "" {
		if err := enterSandbox(dir); err != nil {
			fmt.Fprintln(os.Stderr, "journeys: cannot isolate the test:", err)
			return 1
		}
		return m.Run()
	}
	if err := refuseStoredResult(); err != nil {
		fmt.Fprintln(os.Stderr, "journeys:", err)
		return 1
	}
	kit, err := os.MkdirTemp("", "yt2aorg-journeys-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "journeys:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(kit) }()
	var missing missingError
	switch err := prepareKit(kit); {
	case errors.As(err, &missing):
		if err := errors.Join(refuseHiddenSkip(missing.Error()), os.Setenv(skipEnv, missing.Error())); err != nil {
			fmt.Fprintln(os.Stderr, "journeys:", err)
			return 1
		}
	case err != nil:
		fmt.Fprintln(os.Stderr, "journeys:", err)
		return 1
	}
	if err := os.Setenv(kitEnv, kit); err != nil {
		return 1
	}
	code := m.Run()
	printKnownDefects(kit)
	return code
}

// refuseStoredResult fails when `go test` is going to keep the result. It
// would show an old pass after a change of the program, because it knows only
// the files of this package. Results of failed runs are never kept.
func refuseStoredResult() error {
	// go test names this file only when it wants to store the result.
	stored := flag.Lookup("test.testlogfile")
	if stored != nil && stored.Value.String() == "" {
		return nil
	}
	return errors.New("add -count=1. Without it Go keeps the result and repeats it after the program has changed")
}

// printKnownDefects names the defects that the journeys met. A pass does not
// mean that they are gone.
func printKnownDefects(kit string) {
	entries, err := os.ReadDir(filepath.Join(kit, defectDir))
	if err != nil || len(entries) == 0 {
		return
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	fmt.Printf("journeys: %d known defects are still there: %s\n", len(names), strings.Join(names, ", "))
}

// missingError says what this machine lacks. The journeys are then skipped.
type missingError string

func (e missingError) Error() string { return string(e) }

// prepareKit builds the program and the media files that every journey uses.
func prepareKit(dir string) error {
	for _, tool := range []string{"yt-dlp", "ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			return missingError(tool + " is not installed")
		}
	}
	if err := probeSandbox(dir); err != nil {
		return err
	}
	if err := os.Mkdir(filepath.Join(dir, defectDir), 0o700); err != nil {
		return err
	}
	if err := makeMedia(dir); err != nil {
		return err
	}
	root, err := sourceTree()
	if err != nil {
		return err
	}
	if err := os.CopyFS(filepath.Join(dir, deployDir), os.DirFS(filepath.Join(root, "deploy"))); err != nil {
		return fmt.Errorf("copy the installer and the notebooks: %w", err)
	}
	if python := findJupyter(); python != "" {
		if err := os.WriteFile(filepath.Join(dir, jupyterFile), []byte(python), 0o600); err != nil {
			return err
		}
	}
	return prepareProgram(root, dir)
}

func sourceTree() (string, error) {
	if named := os.Getenv(sourceEnv); named != "" {
		return filepath.Abs(named)
	}
	root, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}").Output()
	if err != nil {
		return "", fmt.Errorf("find the source tree: %w", err)
	}
	return strings.TrimSpace(string(root)), nil
}

// buildProgram builds yt2aorg like a release, or takes the program that
// binaryEnv names.
func buildProgram(root, target string) error {
	if ready := os.Getenv(binaryEnv); ready != "" {
		ready, err := filepath.Abs(ready)
		if err != nil {
			return err
		}
		if _, err := os.Stat(ready); err != nil { // #nosec G703 -- named by the person who runs the test
			return fmt.Errorf("%s: %w", binaryEnv, err)
		}
		return os.Symlink(ready, target)
	}
	build := exec.Command("go", "build", "-trimpath", "-o", target, "./cmd/yt2aorg") // #nosec G204 -- fixed command
	build.Dir = root
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		return fmt.Errorf("build yt2aorg: %w\n%s", err, out)
	}
	return nil
}

// journey runs one user's story in a sandbox of its own. The test starts
// itself again in new namespaces, so journeys can run side by side: each has
// its own loopback interface, port 443 and disk.
func journey(t *testing.T, limit time.Duration, story func(*world)) {
	t.Helper()
	if reason := os.Getenv(skipEnv); reason != "" {
		t.Skip("journeys cannot run here: " + reason)
	}
	if os.Getenv(sandboxEnv) != "" {
		story(newWorld(t))
		return
	}
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), limit+10*time.Second)
	defer cancel()
	out, err := runInSandbox(ctx, t.TempDir(), "-test.run=^"+t.Name()+"$", "-test.v", "-test.timeout="+limit.String())
	t.Logf("in the sandbox:\n%s", out)
	if err != nil {
		t.Fatalf("the journey failed: %v", err)
	}
}

// runInSandbox runs this test program with args in new user, mount, network
// and process namespaces. When the call returns, everything that was started
// inside is gone, because the kernel ends a process namespace with its first
// process.
func runInSandbox(ctx context.Context, dir string, args ...string) ([]byte, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// Pdeathsig belongs to the thread that starts the process.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cmd := exec.CommandContext(ctx, self, args...) // #nosec G204 -- this program
	cmd.Dir = dir
	cmd.Env = sandboxEnvironment(dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWNET |
			syscall.CLONE_NEWPID | syscall.CLONE_NEWIPC,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
		Pdeathsig:   syscall.SIGKILL,
	}
	return cmd.CombinedOutput()
}

// sandboxEnvironment is everything that gets into a sandbox. A proxy, an XDG
// directory or a certificate variable of the developer must not decide whether
// a journey passes.
func sandboxEnvironment(dir string) []string {
	return []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir, "LANG=C.UTF-8",
		sandboxEnv + "=" + dir, kitEnv + "=" + os.Getenv(kitEnv),
	}
}

// probeSandbox reports whether this machine lets an ordinary user isolate a
// process like the journeys need it.
func probeSandbox(kit string) error {
	dir := filepath.Join(kit, "probe")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if out, err := runInSandbox(ctx, dir, "-test.run=^$"); err != nil {
		return missingError(fmt.Sprintf("unprivileged namespaces do not work (%v): %s", err, strings.TrimSpace(string(out))))
	}
	return nil
}
