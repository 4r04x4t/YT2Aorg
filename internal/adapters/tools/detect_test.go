package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"
)

// helperEnv makes the test binary act as a fake tool that prints its
// arguments' version output; see TestMain.
const helperEnv = "YT2AORG_TOOLS_HELPER"

// pidFileEnv names the file where the "hang" helper writes its grandchild's
// process ID.
const pidFileEnv = "YT2AORG_TOOLS_PIDFILE"

// helperSleep is how long the hanging helpers sleep; far longer than any
// test waits.
const helperSleep = 60 * time.Second

func withToolHelperEnvironment() Option {
	return func(manager *Manager) {
		manager.envKeys = []string{helperEnv, pidFileEnv}
	}
}

func TestMain(m *testing.M) {
	switch os.Getenv(helperEnv) {
	case "":
		os.Exit(m.Run())
	case "version":
		fmt.Println()
		fmt.Println("deno 2.9.8 (stable, release, x86_64-unknown-linux-gnu)")
		fmt.Println("v8 14.0")
		os.Exit(0)
	case "hang":
		hangWithGrandchild()
	case "sleep":
		time.Sleep(helperSleep)
		os.Exit(0)
	case "secrets":
		fmt.Printf("%s|%s|%s",
			os.Getenv("YT2AORG_TELEGRAM_TOKEN"),
			os.Getenv("IA_ACCESS_KEY_ID"),
			os.Getenv("IA_SECRET_ACCESS_KEY"),
		)
		os.Exit(0)
	default:
		fmt.Fprintln(os.Stderr, "boom")
		os.Exit(3)
	}
}

// hangWithGrandchild starts a sleeping copy of the test binary that inherits
// stdout, the way a PyInstaller onefile bootloader forks the real program,
// records its process ID and then sleeps itself.
func hangWithGrandchild() {
	self, err := os.Executable()
	if err != nil {
		os.Exit(4)
	}
	child := exec.Command(self) //nolint:gosec // G204: the test binary itself
	child.Env = append(os.Environ(), helperEnv+"=sleep")
	child.Stdout = os.Stdout
	if err := child.Start(); err != nil {
		os.Exit(5)
	}
	pidFile := os.Getenv(pidFileEnv)                                                              // set by detectHanging to a test temp file
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil { //nolint:gosec // G703: test-controlled path
		os.Exit(6)
	}
	time.Sleep(helperSleep)
	os.Exit(0)
}

type runCall struct {
	path string
	args []string
}

// fakeRunner records calls and returns canned output.
type fakeRunner struct {
	out   string
	err   error
	calls []runCall
}

func (f *fakeRunner) run(_ context.Context, path string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, runCall{path: path, args: args})
	return []byte(f.out), f.err
}

func noLookPath(string) (string, error) { return "", exec.ErrNotFound }

func writeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDetectPrefersDataDirBin(t *testing.T) {
	tests := []struct {
		name        string
		out         string
		wantArgs    []string
		wantVersion string
		wantLine    string
	}{
		{
			name:        YtDlp,
			out:         "2026.12.06\n",
			wantArgs:    []string{"--version"},
			wantVersion: "2026.12.06",
			wantLine:    "2026.12.06",
		},
		{
			name:        Deno,
			out:         "deno 2.9.8 (stable, release, x86_64-unknown-linux-gnu)\nv8 14.0\ntypescript 5.9\n",
			wantArgs:    []string{"--version"},
			wantVersion: "2.9.8",
			wantLine:    "deno 2.9.8 (stable, release, x86_64-unknown-linux-gnu)",
		},
		{
			name:        FFmpeg,
			out:         "\r\nffmpeg version n9.1 Copyright (c) 2000-2026 the FFmpeg developers\r\nbuilt with gcc\r\n",
			wantArgs:    []string{"-version"},
			wantVersion: "n9.1",
			wantLine:    "ffmpeg version n9.1 Copyright (c) 2000-2026 the FFmpeg developers",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dataDir := t.TempDir()
			m := New(dataDir, WithLookPath(func(string) (string, error) {
				t.Fatal("PATH must not be searched when the data directory has the tool")
				return "", nil
			}))
			fake := &fakeRunner{out: tt.out}
			m.run = fake.run
			want := filepath.Join(dataDir, "bin", exeName(tt.name, goosRuntime()))
			writeExecutable(t, want)

			got, err := m.Detect(context.Background(), tt.name)
			if err != nil {
				t.Fatalf("Detect() error = %v", err)
			}
			wantTool := Tool{Name: tt.name, Path: want, Version: tt.wantVersion, VersionLine: tt.wantLine, Managed: true}
			if got != wantTool {
				t.Fatalf("Detect() = %+v, want %+v", got, wantTool)
			}
			wantCalls := []runCall{{path: want, args: tt.wantArgs}}
			if !reflect.DeepEqual(fake.calls, wantCalls) {
				t.Fatalf("runner calls = %+v, want %+v", fake.calls, wantCalls)
			}
		})
	}
}

func TestDetectFallsBackToPath(t *testing.T) {
	dataDir := t.TempDir()
	// A directory with the tool's name in bin must be ignored.
	if err := os.MkdirAll(filepath.Join(dataDir, "bin", exeName(FFmpeg, goosRuntime())), 0o750); err != nil {
		t.Fatal(err)
	}
	var looked string
	m := New(dataDir, WithLookPath(func(name string) (string, error) {
		looked = name
		return "/usr/bin/ffmpeg", nil
	}))
	fake := &fakeRunner{out: "ffmpeg version 7.1.1-1 Copyright\n"}
	m.run = fake.run

	got, err := m.Detect(context.Background(), FFmpeg)
	if err != nil {
		t.Fatalf("Detect() error = %v", err)
	}
	if looked != FFmpeg {
		t.Fatalf("lookPath(%q), want %q", looked, FFmpeg)
	}
	want := Tool{Name: FFmpeg, Path: "/usr/bin/ffmpeg", Version: "7.1.1-1", VersionLine: "ffmpeg version 7.1.1-1 Copyright"}
	if got != want {
		t.Fatalf("Detect() = %+v, want %+v", got, want)
	}
}

func TestDetectErrors(t *testing.T) {
	runErr := errors.New("exit status 1")
	tests := []struct {
		name    string
		tool    string
		out     string
		runErr  error
		wantErr error
	}{
		{name: "unknown tool", tool: "curl", wantErr: ErrUnknownTool},
		{name: "not installed", tool: YtDlp, wantErr: ErrNotFound},
		{name: "version command fails", tool: Deno, runErr: runErr, wantErr: runErr},
		{name: "no version output", tool: YtDlp, out: " \n\n", wantErr: ErrNoVersion},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dataDir := t.TempDir()
			m := New(dataDir, WithLookPath(noLookPath))
			m.run = (&fakeRunner{out: tt.out, err: tt.runErr}).run
			if tt.wantErr != ErrNotFound && tt.wantErr != ErrUnknownTool {
				writeExecutable(t, filepath.Join(dataDir, "bin", exeName(tt.tool, goosRuntime())))
			}
			_, err := m.Detect(context.Background(), tt.tool)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Detect() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestRunCommandDoesNotInheritApplicationSecrets(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperEnv, "secrets")
	t.Setenv("YT2AORG_TELEGRAM_TOKEN", "bot-secret")
	t.Setenv("IA_ACCESS_KEY_ID", "archive-access")
	t.Setenv("IA_SECRET_ACCESS_KEY", "archive-secret")
	output, err := runCommand(t.Context(), self, []string{helperEnv}, "--version")
	if err != nil {
		t.Fatal(err)
	}
	if string(output) != "||" {
		t.Fatalf("child inherited application secrets: %q", output)
	}
}

func TestDetectRunsRealProcess(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := New(t.TempDir(),
		WithLookPath(func(string) (string, error) { return self, nil }),
		withToolHelperEnvironment(),
	)

	t.Setenv(helperEnv, "version")
	got, err := m.Detect(context.Background(), Deno)
	if err != nil {
		t.Fatalf("Detect() error = %v", err)
	}
	if got.Version != "2.9.8" || got.Path != self || got.Managed {
		t.Fatalf("Detect() = %+v, want version 2.9.8 from %s", got, self)
	}

	t.Setenv(helperEnv, "fail")
	if _, err := m.Detect(context.Background(), Deno); err == nil {
		t.Fatal("Detect() error = nil, want error for a failing tool")
	}
}

// detectHanging runs Detect on a tool that leaves a grandchild holding its
// stdout and returns the grandchild's process ID and how long Detect took.
func detectHanging(t *testing.T) (pid int, elapsed time.Duration) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	t.Setenv(helperEnv, "hang")
	t.Setenv(pidFileEnv, pidFile)
	m := New(t.TempDir(),
		WithLookPath(func(string) (string, error) { return self, nil }),
		withToolHelperEnvironment(),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = m.Detect(ctx, YtDlp)
	elapsed = time.Since(start)
	if err == nil {
		t.Fatal("Detect() error = nil, want an error for a hanging tool")
	}
	b, err := os.ReadFile(pidFile) //nolint:gosec // G304: test temp file
	if err != nil {
		t.Fatalf("grandchild PID: %v", err)
	}
	if pid, err = strconv.Atoi(string(b)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	})
	return pid, elapsed
}

func TestDetectReturnsWhenGrandchildHoldsStdout(t *testing.T) {
	_, elapsed := detectHanging(t)
	if limit := 500*time.Millisecond + versionWaitDelay + 3*time.Second; elapsed > limit {
		t.Fatalf("Detect() took %v, want at most %v after the deadline", elapsed, limit)
	}
}

func TestExeName(t *testing.T) {
	tests := []struct {
		name, goos, want string
	}{
		{name: YtDlp, goos: "linux", want: "yt-dlp"},
		{name: Deno, goos: "windows", want: "deno.exe"},
		{name: FFmpeg, goos: "freebsd", want: "ffmpeg"},
	}
	for _, tt := range tests {
		if got := exeName(tt.name, tt.goos); got != tt.want {
			t.Errorf("exeName(%q, %q) = %q, want %q", tt.name, tt.goos, got, tt.want)
		}
	}
}

func TestBinDir(t *testing.T) {
	dataDir := t.TempDir()
	if got, want := New(dataDir).BinDir(), filepath.Join(dataDir, "bin"); got != want {
		t.Fatalf("BinDir() = %q, want %q", got, want)
	}
}
