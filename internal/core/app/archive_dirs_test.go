package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ownedDirs counts the directories that are in use.
type ownedDirs struct {
	made, used int
	bases      []string
}

func (d *ownedDirs) Create(base string) (string, func() error, error) {
	d.made++
	d.used++
	d.bases = append(d.bases, base)
	dir, err := os.MkdirTemp(base, "owned-")
	return dir, func() error {
		d.used--
		return os.RemoveAll(dir)
	}, err
}

// Whoever makes the directories has to learn when a video is finished, whatever
// its outcome.
func TestEveryVideoGivesItsDirectoryBack(t *testing.T) {
	for _, broken := range []error{nil, domain.ErrIncompleteDownload} {
		e := newEnv()
		e.archive.uploadErr = broken
		archiver, dirs := e.archiver(t), &ownedDirs{}
		archiver.Dirs = dirs
		if err := os.MkdirAll(archiver.WorkDir, 0o700); err != nil {
			t.Fatal(err)
		}
		report, err := archiver.Archive(t.Context(), videoURL, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := report.Results[0]; !errors.Is(got.Err, broken) || (broken == nil) != (got.Status == StatusDone) {
			t.Fatalf("result = %+v", got)
		}
		if dirs.made != 1 || dirs.used != 0 || dirs.bases[0] != archiver.WorkDir {
			t.Errorf("dirs = %+v", dirs)
		}
		if left, _ := filepath.Glob(filepath.Join(archiver.WorkDir, "*")); len(left) != 0 {
			t.Errorf("left are %v", left)
		}
	}
}
