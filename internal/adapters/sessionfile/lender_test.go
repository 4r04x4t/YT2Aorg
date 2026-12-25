package sessionfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const secret = "s3cr3t-c00kie-value"

// fakeVault lends one fixed file.
type fakeVault struct {
	lendErr, backErr error
	returned         []string
}

func (v *fakeVault) Lend(context.Context, domain.SessionRef) (access.Loan, error) {
	return access.Loan{Cookies: []byte("cookies " + secret + "\n")}, v.lendErr
}

func (v *fakeVault) GiveBack(ctx context.Context, _ access.Loan, data []byte) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	v.returned = append(v.returned, string(data))
	return v.backErr
}

func ref() domain.SessionRef { return domain.SessionRef{ID: "s1", Owner: domain.OwnerOf(7)} }

func TestLenderLendsAPrivateFileForOneCall(t *testing.T) {
	vault := &fakeVault{}
	dir := filepath.Join(t.TempDir(), "work")
	lender := New(vault, dir, func(err error) { t.Error(err) })
	ctx, cancel := context.WithCancel(t.Context())
	path, done, err := lender.Open(ctx, ref())
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(path) {
		t.Errorf("path %s is relative, but yt-dlp runs in another directory", path)
	}
	if runtime.GOOS != "windows" {
		for place, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
			if info, err := os.Stat(place); err != nil || info.Mode().Perm() != want {
				t.Errorf("%s: mode %v, %v; want %v", place, info.Mode(), err, want)
			}
		}
	}
	if raw, err := os.ReadFile(path); err != nil || !strings.Contains(string(raw), secret) { // #nosec G304 -- a file of this test
		t.Errorf("file: %v", err)
	}
	if err := os.WriteFile(path, []byte("renewed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cancel() // the job was stopped; what the call renewed still counts
	done()
	done() // a second call does nothing
	if len(vault.returned) != 1 || vault.returned[0] != "renewed\n" {
		t.Errorf("returned %q", vault.returned)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("left behind: %v, %v", entries, err)
	}
}

func TestLenderReportsProblems(t *testing.T) {
	t.Run("no session", func(t *testing.T) {
		lender := New(&fakeVault{lendErr: domain.ErrSessionNotFound}, t.TempDir(), nil)
		if _, _, err := lender.Open(t.Context(), ref()); !errors.Is(err, domain.ErrSessionNotFound) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("no place for the file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "private-name")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		_, _, err := New(&fakeVault{}, file, nil).Open(t.Context(), ref())
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("cookies cannot be stored", func(t *testing.T) {
		var reported error
		lender := New(&fakeVault{backErr: errors.New("disk full")}, t.TempDir(), func(err error) { reported = err })
		_, done, err := lender.Open(t.Context(), ref())
		if err != nil {
			t.Fatal(err)
		}
		done()
		if reported == nil || strings.Contains(reported.Error(), secret) {
			t.Errorf("reported %v", reported)
		}
	})
	t.Run("the program deleted the file", func(t *testing.T) {
		vault := &fakeVault{}
		lender := New(vault, t.TempDir(), func(err error) { t.Error(err) })
		path, done, err := lender.Open(t.Context(), ref())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		done()
		if len(vault.returned) != 0 {
			t.Errorf("returned %q", vault.returned)
		}
	})
}

// leave makes what a killed process leaves: an open login whose lock is free.
func leave(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{fileName: secret, lockName: ""} {
		if err := os.WriteFile(filepath.Join(path, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestLenderRemovesLeftovers(t *testing.T) {
	for name, clean := range map[string]func(*Lender) func(){
		"when it is told to": func(l *Lender) func() { l.Clean(); return func() {} },
		"before it lends a login": func(l *Lender) func() {
			path, done, err := l.Open(t.Context(), ref())
			if err != nil || !exists(path) {
				t.Fatalf("lend: %v", err)
			}
			return done
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			left, unrelated := leave(t, dir, dirPrefix+"1"), leave(t, dir, "live-segments")
			defer clean(New(&fakeVault{}, dir, func(err error) { t.Error(err) }))()
			if exists(left) || !exists(unrelated) {
				t.Errorf("the login is still there: %t; something else is there: %t", exists(left), exists(unrelated))
			}
		})
	}
}

// TestLenderSparesOtherProcesses: a command must not delete the login that the
// server uses at the moment. A second Lender locks like another process.
func TestLenderSparesOtherProcesses(t *testing.T) {
	dir := t.TempDir()
	server := New(&fakeVault{}, dir, func(err error) { t.Error(err) })
	command := New(&fakeVault{}, dir, func(err error) { t.Error(err) })
	first, firstDone, err := server.Open(t.Context(), ref())
	if err != nil {
		t.Fatal(err)
	}
	second, secondDone, err := server.Open(t.Context(), ref())
	if err != nil {
		t.Fatal(err)
	}
	left := leave(t, dir, dirPrefix+"killed")
	command.Clean()
	if exists(left) || !exists(first) || !exists(second) {
		t.Errorf("of a killed process: there %t; in use: there %t and %t", exists(left), exists(first), exists(second))
	}
	own, ownDone, err := command.Open(t.Context(), ref())
	if err != nil {
		t.Fatal(err)
	}
	ownDone()
	firstDone()
	server.Clean()
	if exists(first) || !exists(second) || exists(own) {
		t.Errorf("returned %t, in use %t, returned by the command %t", exists(first), exists(second), exists(own))
	}
	secondDone()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("left behind: %v, %v", entries, err)
	}
}

// TestLendersThatCleanUpAtTheSameTime: one makes a directory while others look
// for leftovers.
func TestLendersThatCleanUpAtTheSameTime(t *testing.T) {
	dir := t.TempDir()
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			lender := New(&fakeVault{}, dir, nil)
			for range 50 {
				path, done, err := lender.Open(t.Context(), ref())
				if err != nil {
					t.Error(err)
					return
				}
				lender.Clean()
				if raw, err := os.ReadFile(path); err != nil || !strings.Contains(string(raw), secret) { // #nosec G304 -- a file of this test
					t.Errorf("the login was deleted while it was in use: %v", err)
				}
				done()
			}
		})
	}
	group.Wait()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("left behind: %v, %v", entries, err)
	}
}

func TestLenderWithoutADirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	New(&fakeVault{}, dir, func(err error) { t.Error(err) }).Clean()
	if exists(dir) {
		t.Error("cleaning up made a directory")
	}
}

func TestLeftoversWithoutLocks(t *testing.T) {
	dir := t.TempDir()
	young, old := leave(t, dir, dirPrefix+"young"), leave(t, dir, dirPrefix+"old")
	for _, path := range []string{young, old} {
		if err := os.Remove(filepath.Join(path, lockName)); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-maxAge - time.Hour)
	if err := os.Chtimes(old, long, long); err != nil {
		t.Fatal(err)
	}
	New(&fakeVault{}, dir, func(err error) { t.Error(err) }).Clean()
	if !exists(young) || exists(old) {
		t.Errorf("young %t, old %t", exists(young), exists(old))
	}
}
