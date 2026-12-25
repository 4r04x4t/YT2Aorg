// Package workdir makes the private directories in which videos are processed,
// and removes those that a killed run left behind.
//
// Every directory holds a lock file that its owner keeps locked. The system
// releases the lock when the owner ends, also after SIGKILL or a power failure.
// A directory whose lock is free is therefore in nobody's use, on any system and
// for any number of programs that share the work directory. A directory without a
// lock file is never touched: only its maker could tell.
package workdir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/filelock"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	prefix = "yt2aorg-"
	// lockName begins with a dot, so it is never taken for a file of a video.
	lockName = ".yt2aorg.lock"
	// emptyAge is the age from which an empty directory without a lock file is
	// no longer one that was made just now.
	emptyAge = time.Hour
)

// madeHere matches the names that Create gives. Live recordings, which may still
// have to be published, are in directories named after their job.
var madeHere = regexp.MustCompile(`^` + prefix + `[0-9]+$`)

// ErrNoOwner reports a directory without a lock file, as versions before this
// package made them. Nobody can tell whether it is in use.
var ErrNoOwner = errors.New("made by an older version, so nobody can tell whether it is in use; delete it when no other yt2aorg runs")

// Dirs implements ports.WorkDirs.
type Dirs struct{}

var _ ports.WorkDirs = Dirs{}

// Create implements ports.WorkDirs. On a file system without locks the directory
// works as well, but a later run cannot clean it up.
func (Dirs) Create(base string) (dir string, remove func() error, err error) {
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", nil, err
	}
	for {
		dir, err = os.MkdirTemp(base, prefix)
		if err != nil {
			return "", nil, err
		}
		lock, err := own(dir)
		switch {
		case errors.Is(err, errTaken):
			continue
		case err != nil:
			return "", nil, errors.Join(err, os.RemoveAll(dir))
		case lock == nil:
			return dir, func() error { return os.RemoveAll(dir) }, nil
		}
		return dir, func() error {
			root, err := os.OpenRoot(base)
			if err != nil {
				return errors.Join(err, lock.Close())
			}
			return errors.Join(clean(root, filepath.Base(dir), lock), root.Close())
		}, nil
	}
}

// errTaken reports that another run looked for leftovers between the making of a
// lock file and the locking of it. It has deleted the directory or is about to.
var errTaken = errors.New("the new directory was taken for a leftover")

// own makes the lock file of a new directory and locks it. lock is nil on a file
// system without locks. The directory then holds no lock file, so no other run
// takes it for a leftover.
func own(dir string) (lock *os.File, err error) {
	path := filepath.Join(dir, lockName)
	lock, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600) // #nosec G304 -- fixed name in a new directory
	if err != nil {
		return nil, err
	}
	locked, err := filelock.TryLock(lock)
	switch {
	case err != nil:
		return nil, errors.Join(lock.Close(), os.Remove(path))
	case !locked || !untouched(lock, path):
		return nil, errors.Join(errTaken, lock.Close())
	}
	return lock, nil
}

// untouched reports whether a lock file that was locked just now is still in its
// place and empty, see clean.
func untouched(lock *os.File, path string) bool {
	mine, err := lock.Stat()
	if err != nil || mine.Size() > 0 {
		return false
	}
	there, err := os.Stat(path)
	return err == nil && os.SameFile(mine, there)
}

// Leftover is a directory that no running program seems to use.
type Leftover struct {
	Path string
	// Size is how many bytes of files were removed with it.
	Size int64
	// Err is why it is still there, nil when it was removed. ErrNoOwner means that
	// only a person can decide about it.
	Err error
}

// RemoveLeftovers deletes the directories in base that were made by Create and
// whose owner is gone. It looks at nothing else and never leaves base.
func (Dirs) RemoveLeftovers(base string) (found []Leftover, err error) {
	root, err := os.OpenRoot(base)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look for leftovers: %w", err)
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("look for leftovers: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !madeHere.MatchString(name) {
			continue
		}
		size, unused, err := removeLeftover(root, name)
		if unused || err != nil {
			found = append(found, Leftover{Path: filepath.Join(base, name), Size: size, Err: err})
		}
	}
	return found, nil
}

// removeLeftover deletes one directory unless somebody uses it.
func removeLeftover(root *os.Root, name string) (size int64, unused bool, err error) {
	lock, err := root.OpenFile(filepath.Join(name, lockName), os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return 0, false, withoutLock(root, name)
	}
	if err != nil {
		return 0, false, err
	}
	locked, err := filelock.TryLock(lock)
	if err != nil || !locked {
		return 0, false, errors.Join(err, lock.Close())
	}
	size = contentSize(root, name)
	if err := clean(root, name, lock); err != nil {
		return 0, true, err
	}
	return size, true, nil
}

// withoutLock deals with a directory that has no lock file: an empty one is what
// a run left that was killed while it made or removed the directory.
func withoutLock(root *os.Root, name string) error {
	content, err := fs.ReadDir(root.FS(), name)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil // its owner has just removed it
	case err != nil:
		return err
	case len(content) > 0:
		return ErrNoOwner
	}
	info, err := root.Stat(name)
	if err != nil || time.Since(info.ModTime()) < emptyAge {
		return nil
	}
	return root.Remove(name)
}

// clean deletes the directory name with everything in it and releases its lock.
// The lock file goes last, so that a later run finds a directory that could not
// be deleted completely. Windows deletes no open file, so the lock is released
// before that. Until then a lock file that is not empty tells own, which may get
// the lock at this moment, that the directory is lost.
func clean(root *os.Root, name string, lock *os.File) error {
	content, err := fs.ReadDir(root.FS(), name)
	for _, entry := range content {
		if entry.Name() != lockName {
			err = errors.Join(err, root.RemoveAll(filepath.Join(name, entry.Name())))
		}
	}
	if err = errors.Join(err, lock.Truncate(1), lock.Close()); err != nil {
		return err
	}
	path := filepath.Join(name, lockName)
	if err := root.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	err = root.Remove(name)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	// A yt-dlp that outlived its killed run may just have added a file.
	if again, markErr := root.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); markErr == nil {
		_ = again.Close()
	}
	return err
}

// contentSize adds up the files in a directory, as far as they can be read.
func contentSize(root *os.Root, name string) int64 {
	var size int64
	_ = fs.WalkDir(root.FS(), filepath.ToSlash(name), func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if info, err := entry.Info(); err == nil {
			size += info.Size()
		}
		return nil
	})
	return size
}
