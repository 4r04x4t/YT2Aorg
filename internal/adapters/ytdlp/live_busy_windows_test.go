package ytdlp

import (
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// holdFile opens a file the way a rename that is just ending or a virus scanner
// does: nobody else may open it until the handle is closed.
func holdFile(t *testing.T, path string, hold time.Duration) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); !fileBusy(err) { //nolint:gosec // G304: the test's own file
		t.Fatalf("the file is not busy: %v", err)
	}
	time.AfterFunc(hold, func() { _ = windows.CloseHandle(handle) })
}

func TestSpoolWaitsForABusyFragment(t *testing.T) {
	t.Parallel()
	run := &spoolRun{source: newTestSource(t), process: &liveProcess{dir: t.TempDir(), watch: newTestWatch()}, exited: make(chan struct{})}
	close(run.exited)
	if err := os.WriteFile(run.path(1), []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	holdFile(t, run.path(1), 200*time.Millisecond)
	var media strings.Builder
	if _, err := run.forward(t.Context(), &media); err != nil || media.String() != "media" {
		t.Errorf("handed over %q, %v", media.String(), err)
	}
}

func TestMoveFileWaitsForABusyFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, held := range []string{"from", "to"} {
		from, to := dir+`\from`, dir+`\to`
		for _, path := range []string{from, to} {
			if err := os.WriteFile(path, []byte(path), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		holdFile(t, dir+`\`+held, 200*time.Millisecond)
		if err := moveFile(from, to); err != nil {
			t.Errorf("%s is held: %v", held, err)
		}
	}
}
