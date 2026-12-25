//go:build unix

package workdir

import (
	"os"
	"path/filepath"
	"testing"
)

// Whoever has opened the lock file before it was deleted must notice it.
func TestCleaningMarksTheLockFile(t *testing.T) {
	base := t.TempDir()
	dir, remove := create(t, base)
	lock, err := os.Open(filepath.Join(dir, lockName)) // #nosec G304 -- test directory
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err := remove(); err != nil {
		t.Fatal(err)
	}
	if info, err := lock.Stat(); err != nil || info.Size() == 0 {
		t.Fatalf("lock file = %+v, %v", info, err)
	}
}

// A directory that cannot be deleted now is one that the next run finds.
func TestFailedRemovalIsRepeated(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may delete everything")
	}
	base := t.TempDir()
	dir, remove := create(t, base)
	stuck := filepath.Join(dir, "stuck")
	write(t, filepath.Join(stuck, "file"), "x")
	mode := func(mode os.FileMode) {
		if err := os.Chmod(stuck, mode); err != nil {
			t.Fatal(err)
		}
	}
	mode(0o500)
	t.Cleanup(func() { _ = os.Chmod(stuck, 0o700) }) // #nosec G302 -- test directory
	if err := remove(); err == nil {
		t.Fatal("remove reports success")
	}
	if found := leftovers(t, base); len(found) != 1 || found[0].Err == nil {
		t.Fatalf("found %v", found)
	}
	mode(0o700)
	if found := leftovers(t, base); len(found) != 1 || found[0].Err != nil {
		t.Fatalf("found %v", found)
	}
	if left := names(t, base); len(left) != 0 {
		t.Fatalf("left are %v", left)
	}
}
