//go:build unix

package queuebackup

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// pipe makes a file that waits like a dead mount when it is opened.
func pipe(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skip("no named pipes here:", err)
	}
}

// A drive that does not answer costs some seconds, not the session.
func TestSaveDoesNotWaitForADriveThatHangs(t *testing.T) {
	t.Parallel()
	dir, q := t.TempDir(), &queue{content: "x"}
	b := newBackup(t, dir, q)
	b.drive.patience = 50 * time.Millisecond
	path := copyPath(dir, 1)
	pipe(t, path)
	if err := b.Save(t.Context()); !errors.Is(err, errBusy) {
		t.Fatalf("Save() = %v, want errBusy", err)
	}
	// It is not waited for again before every file.
	b.drive.patience = time.Hour
	if err := b.Save(t.Context()); !errors.Is(err, errBusy) {
		t.Fatalf("Save() = %v, want errBusy", err)
	}
	// Once the drive answers, the copies go on.
	reader, err := os.Open(path) // #nosec G304 -- made above
	if err != nil {
		t.Fatal(err)
	}
	<-b.busy
	if err := errors.Join(reader.Close(), os.Remove(path)); err != nil {
		t.Fatal(err)
	}
	b.drive.patience = 0
	mustSave(t, b, q, "after the pause")
	wantRestored(t, dir, "after the pause")
}

// The connection to the drive may have died since the last step.
func TestTheFirstLookDoesNotWaitForADriveThatHangs(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"session.json", "queue-1.json"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := &Drive{Dir: t.TempDir(), Session: "mine"}
			path := filepath.Join(d.Dir, name)
			if name != "session.json" { // these are the copies of this session
				if err := d.Take(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			pipe(t, path)
			d.patience = 50 * time.Millisecond
			if _, err := d.Open(t.Context(), nil); !errors.Is(err, errBusy) {
				t.Errorf("Open() = %v, want errBusy", err)
			}
			if name == "session.json" {
				if _, err := d.Free(t.Context(), nil); !errors.Is(err, errBusy) {
					t.Errorf("Free() = %v, want errBusy", err)
				}
			} else if _, err := d.Newest(t.Context()); !errors.Is(err, errBusy) {
				t.Errorf("Newest() = %v, want errBusy", err)
			}
			// Let the goroutines end, so that they do not outlive the test.
			if writer, err := os.OpenFile(path, os.O_RDWR, 0o600); err == nil { // #nosec G304 -- made above
				_ = writer.Close()
			}
		})
	}
}
