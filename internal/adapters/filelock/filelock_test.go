package filelock

import (
	"os"
	"path/filepath"
	"testing"
)

func open(t *testing.T, path string) *os.File {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- test directory
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func try(t *testing.T, file *os.File, want bool) {
	t.Helper()
	locked, err := TryLock(file)
	if err != nil || locked != want {
		t.Fatalf("TryLock = %t, %v; want %t", locked, err, want)
	}
}

// The lock belongs to the open file, so it also keeps out the same process.
func TestLockIsExclusiveUntilItIsReleased(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	first, second := open(t, path), open(t, path)
	try(t, first, true)
	try(t, second, false)
	if err := Unlock(first); err != nil {
		t.Fatal(err)
	}
	try(t, second, true)
	try(t, first, false)
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	try(t, first, true)
}
