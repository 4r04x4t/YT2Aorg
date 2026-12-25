package itemclaim

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/filelock"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const item = "youtube-aaaaaaaaaaa"

func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestClaim(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "items")
	first, _, err := Dir{dir}.Claim(item, "job-1")
	if err != nil || first == nil {
		t.Fatal(first, err)
	}
	if _, unsupported := first.(free); unsupported {
		t.Skip(filelock.ErrUnsupported)
	}
	if second, holder, err := (Dir{dir}).Claim(item, ""); second != nil || holder != "job-1" || err != nil {
		t.Errorf("a second claim: %v, held by %q, %v", second, holder, err)
	}
	if other, _, err := (Dir{dir}).Claim("youtube-bbbbbbbbbbb", ""); err != nil || other == nil {
		t.Errorf("another item: %v", err)
	} else {
		other.Release()
	}
	first.Release()
	if _, _, err := (Dir{dir}).Claim("../x", ""); err == nil {
		t.Error("an identifier with a path was accepted")
	}
}

// What was sent and is not listed yet outlives the program that sent it.
func TestSentStaysNoted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "items")
	first, _, err := Dir{dir}.Claim(item, "job-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, unsupported := first.(free); unsupported {
		t.Skip(filelock.ErrUnsupported)
	}
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	if err := first.SetSent(domain.SentItem{Job: "job-1", At: at}); err != nil {
		t.Fatal(err)
	}
	first.Release()

	second, _, err := Dir{dir}.Claim(item, "")
	if err != nil || second == nil || second.Sent().Job != "job-1" || !second.Sent().At.Equal(at) {
		t.Fatalf("after the release: %+v, %v", second, err)
	}
	if err := second.SetSent(domain.SentItem{}); err != nil {
		t.Fatal(err)
	}
	second.Release()
	if left := files(t, dir); len(left) > 0 {
		t.Errorf("nothing is noted, and still there are %q", left)
	}
}

func TestOldNotesAreDeleted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "old"+suffix)
	for _, name := range []string{path, filepath.Join(dir, "other.txt")} {
		if err := errors.Join(os.WriteFile(name, []byte("{}"), 0o600), os.Chtimes(name, time.Time{}, time.Now().Add(-oldAge-time.Hour))); err != nil {
			t.Fatal(err)
		}
	}
	c, _, err := Dir{dir}.Claim(item, "")
	if err != nil {
		t.Fatal(err)
	}
	c.Release()
	if left := files(t, dir); len(left) != 1 || left[0] != "other.txt" {
		t.Errorf("left: %q", left)
	}
}

// Only one of many may have the item at a time, also while files come and go.
func TestClaimsOfMany(t *testing.T) {
	dir := t.TempDir()
	var holders, got atomic.Int32
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			for range 50 {
				c, _, err := Dir{dir}.Claim(item, "")
				if err != nil {
					t.Error(err)
					return
				}
				if c == nil {
					continue
				}
				if _, unsupported := c.(free); unsupported {
					return
				}
				got.Add(1)
				if n := holders.Add(1); n != 1 {
					t.Errorf("%d have the item", n)
				}
				holders.Add(-1)
				c.Release()
			}
		})
	}
	group.Wait()
	t.Logf("%d claims", got.Load())
}
