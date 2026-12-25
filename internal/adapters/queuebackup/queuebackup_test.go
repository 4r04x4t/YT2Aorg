package queuebackup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// queue is a stand-in for the database; its content is one line of text.
type queue struct{ content string }

func (q *queue) snapshot(_ context.Context, path string) error {
	return os.WriteFile(path, []byte(q.content), 0o600)
}

func newBackup(t *testing.T, dir string, q *queue) *Backup {
	t.Helper()
	b, err := (&Drive{Dir: dir, Session: "mine"}).Open(t.Context(), q.snapshot)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustSave(t *testing.T, b *Backup, q *queue, content string) {
	t.Helper()
	q.content = content
	if err := b.Save(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func restored(t *testing.T, dir string) (string, error) {
	t.Helper()
	newest, err := (&Drive{Dir: dir}).Newest(t.Context())
	if err != nil {
		return "", err
	}
	if age := time.Since(newest.SavedAt); age < 0 || age > time.Minute {
		t.Errorf("the copy is said to be %s old", age)
	}
	target := filepath.Join(t.TempDir(), "home", "jobs.sqlite")
	if err := newest.WriteTo(target); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(target) // #nosec G304 -- a file of this test
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 { // Windows has no such mode
		t.Errorf("mode of the restored queue: %v", info.Mode())
	}
	return string(content), nil
}

func wantRestored(t *testing.T, dir, want string) {
	t.Helper()
	if got, err := restored(t, dir); err != nil || got != want {
		t.Fatalf("restored %q, %v; want %q", got, err, want)
	}
}

func TestNewestReturnsTheNewestCopy(t *testing.T) {
	t.Parallel()
	dir, q := filepath.Join(t.TempDir(), "MyDrive", "YT2Aorg"), &queue{}
	b := newBackup(t, dir, q)
	for _, content := range []string{"one", "two, which is longer", "three"} {
		mustSave(t, b, q, content)
		wantRestored(t, dir, content)
	}
	// The next run goes on with the numbers of this one.
	mustSave(t, newBackup(t, dir, q), q, "four")
	wantRestored(t, dir, "four")
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 5 {
		t.Fatalf("the directory holds %v, %v; want two copies with their notes and session.json", files, err)
	}
}

// The machine can vanish at any point of a write. Whatever it leaves, the copy
// before is still there.
func TestNewestSurvivesACopyThatBrokeOff(t *testing.T) {
	t.Parallel()
	for name, breakOff := range map[string]func(dir string) error{
		"half of the file": func(dir string) error { return os.Truncate(copyPath(dir, 0), 2) },
		"an empty file":    func(dir string) error { return os.Truncate(copyPath(dir, 0), 0) },
		"no new note": func(dir string) error {
			return os.WriteFile(copyPath(dir, 0), []byte("newer, but the note is the old one"), 0o600)
		},
		"half of the note":      func(dir string) error { return os.Truncate(notePath(dir, 0), 9) },
		"a note without a file": func(dir string) error { return os.Remove(copyPath(dir, 0)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, q := t.TempDir(), &queue{}
			b := newBackup(t, dir, q)
			mustSave(t, b, q, "older") // number 1 goes to the second file
			mustSave(t, b, q, "newer")
			if err := breakOff(dir); err != nil {
				t.Fatal(err)
			}
			wantRestored(t, dir, "older")
			// The next session writes over the broken copy and not over the good one.
			b = newBackup(t, dir, q)
			if next := (b.number + 1) % copies; next != 0 {
				t.Errorf("the next copy goes to file %d, which holds the good one", next+1)
			}
			mustSave(t, b, q, "newest")
			wantRestored(t, dir, "newest")
		})
	}
}

// A copy that cannot be written, for example because the drive is full, must
// not cost the good one, however often it is tried.
func TestFailedCopiesSpareTheGoodOne(t *testing.T) {
	t.Parallel()
	dir, q := t.TempDir(), &queue{}
	b := newBackup(t, dir, q)
	mustSave(t, b, q, "older")
	mustSave(t, b, q, "newer")
	// The third copy belongs into the second file. A directory there fails for
	// every user, also for root.
	blocked := copyPath(dir, 1)
	if err := errors.Join(os.Remove(blocked), os.Mkdir(blocked, 0o700)); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := b.Save(t.Context()); err == nil {
			t.Fatal("Save() wrote over a directory")
		}
		wantRestored(t, dir, "newer")
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	mustSave(t, b, q, "newest")
	wantRestored(t, dir, "newest")
}

func TestNewestWithoutACopy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, empty := range []string{dir, filepath.Join(dir, "missing")} {
		if _, err := restored(t, empty); !errors.Is(err, domain.ErrNoQueueCopy) || errors.Is(err, domain.ErrQueueCopyDamaged) {
			t.Errorf("%s: %v", empty, err)
		}
	}
	q := &queue{}
	mustSave(t, newBackup(t, dir, q), q, "only one")
	if err := os.Truncate(copyPath(dir, 1), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := restored(t, dir); !errors.Is(err, domain.ErrQueueCopyDamaged) || !strings.Contains(err.Error(), "incomplete") {
		t.Errorf("a broken copy: %v", err)
	}
	if err := os.Remove(copyPath(dir, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := restored(t, dir); !errors.Is(err, domain.ErrQueueCopyDamaged) {
		t.Errorf("a note without its copy: %v", err)
	}
}

func TestWriteToNeverReplacesAQueue(t *testing.T) {
	t.Parallel()
	target := filepath.Join(t.TempDir(), "jobs.sqlite")
	if err := os.WriteFile(target, []byte("the queue of this computer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (Copy{content: []byte("copy")}).WriteTo(target); !errors.Is(err, os.ErrExist) {
		t.Errorf("err = %v, want ErrExist", err)
	}
	got, _ := os.ReadFile(target) // #nosec G304 -- a file of this test
	if string(got) != "the queue of this computer" {
		t.Errorf("the queue was replaced by %q", got)
	}
}

func TestSaveReportsProblems(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	broken := errors.New("disk I/O error")
	b, err := (&Drive{Dir: dir, Session: "mine"}).Open(t.Context(), func(context.Context, string) error { return broken })
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Save(t.Context()); !errors.Is(err, broken) {
		t.Errorf("Save() = %v, want the reason", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plain"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	plain := &Drive{Dir: filepath.Join(dir, "plain"), Session: "mine"}
	if _, err := plain.Open(t.Context(), nil); err == nil {
		t.Error("Open() accepted a file as the directory")
	}
	if err := plain.Take(t.Context()); err == nil {
		t.Error("Take() accepted a file as the directory")
	}
	q := &queue{content: "x"}
	gone := newBackup(t, filepath.Join(dir, "unmounted"), q)
	if err := os.RemoveAll(gone.drive.Dir); err != nil {
		t.Fatal(err)
	}
	if err := gone.Save(t.Context()); err == nil || !strings.Contains(err.Error(), "unmounted") {
		t.Errorf("Save() to a directory that is gone = %v", err)
	}
}
