// Package sessionfile gives yt-dlp the cookies of a stored login session. They
// are on the disk only while a call runs, in a private file of its own.
package sessionfile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/filelock"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// dirPrefix is followed by a random part.
	dirPrefix = "yt2aorg-login-"
	fileName  = "cookies.txt"
	// lockName is an empty file that the owner of a directory keeps locked. The
	// system releases the lock when the owner ends, whatever ends it, so a free
	// lock proves that nobody uses the directory.
	lockName = ".lock"
	// maxReturned is more than any file that a call can leave.
	maxReturned = 4 << 20
	// giveBackTime bounds the work after a call, also when the job was stopped.
	giveBackTime = 30 * time.Second
	// maxAge is when a directory without a lock file is a leftover. It was made on
	// a file system without locks, or its owner was killed at that moment.
	maxAge = 7 * 24 * time.Hour
)

// vault opens the stored cookies; *access.Vault implements it.
type vault interface {
	Lend(ctx context.Context, ref domain.SessionRef) (access.Loan, error)
	GiveBack(ctx context.Context, loan access.Loan, returned []byte) error
}

// Lender implements ports.SessionFiles. It is safe for concurrent use.
type Lender struct {
	vault vault
	dir   string
	onErr func(error)
}

var _ ports.SessionFiles = (*Lender)(nil)

// New returns a Lender that writes below dir. onErr, when set, receives problems
// with storing renewed cookies; they do not concern the call itself.
func New(vault vault, dir string, onErr func(error)) *Lender {
	return &Lender{vault: vault, dir: dir, onErr: onErr}
}

// Open implements ports.SessionFiles.
func (l *Lender) Open(ctx context.Context, ref domain.SessionRef) (string, func(), error) {
	loan, err := l.vault.Lend(ctx, ref)
	if err != nil {
		return "", nil, err
	}
	dir, err := l.newDir()
	if err != nil {
		return "", nil, privateError("create private directory for the login", err)
	}
	path := filepath.Join(dir.path, fileName)
	if err := os.WriteFile(path, loan.Cookies, 0o600); err != nil {
		l.remove(dir)
		return "", nil, privateError("write private file for the login", err)
	}
	var once sync.Once
	return path, func() {
		once.Do(func() {
			returned, err := readReturned(path)
			l.remove(dir)
			if err == nil && returned != nil {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), giveBackTime)
				defer cancel()
				err = l.vault.GiveBack(ctx, loan, returned)
			}
			if err != nil {
				l.report(err)
			}
		})
	}, nil
}

// loanDir is the directory for one call. lock is nil on a file system without
// locks.
type loanDir struct {
	path string
	lock *os.File
}

// newDir makes the directory for one call, after it has deleted those that killed
// processes left.
func (l *Lender) newDir() (loanDir, error) {
	base, err := filepath.Abs(l.dir)
	if err != nil {
		return loanDir{}, err
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return loanDir{}, err
	}
	l.clean(base)
	for {
		path, err := os.MkdirTemp(base, dirPrefix+"*") // mode 0700
		if err != nil {
			return loanDir{}, err
		}
		lock, err := own(path)
		if errors.Is(err, errTaken) {
			continue
		}
		if err != nil {
			return loanDir{}, errors.Join(err, os.RemoveAll(path))
		}
		return loanDir{path: path, lock: lock}, nil
	}
}

// errTaken reports that another process, which looked for leftovers, got the lock
// of a new directory first. It deletes the directory.
var errTaken = errors.New("the new directory was taken for a leftover")

// own locks a new directory. No login is written before that.
func own(dir string) (*os.File, error) {
	path := filepath.Join(dir, lockName)
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600) // #nosec G304 -- a fixed name in a new directory
	if errors.Is(err, os.ErrNotExist) {
		return nil, errTaken
	}
	if err != nil {
		return nil, err
	}
	switch locked, err := filelock.TryLock(lock); {
	case err != nil: // no locks here
		return nil, errors.Join(lock.Close(), os.Remove(path))
	case !locked || !unmarked(lock, path):
		return nil, errors.Join(errTaken, lock.Close())
	}
	return lock, nil
}

// unmarked reports whether a lock file is still in its place and empty, see
// discard.
func unmarked(lock *os.File, path string) bool {
	mine, err := lock.Stat()
	if err != nil || mine.Size() > 0 {
		return false
	}
	there, err := os.Stat(path)
	return err == nil && os.SameFile(mine, there)
}

func (l *Lender) remove(dir loanDir) {
	if err := discard(dir.path, dir.lock); err != nil {
		l.report(privateError("delete private file of the login", err))
	}
}

// discard deletes a directory whose lock is held. The login goes first. The lock
// has to be released before its file can be deleted on Windows; until then a lock
// file that is not empty tells own that the directory is lost.
func discard(path string, lock *os.File) error {
	err := os.Remove(filepath.Join(path, fileName))
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if lock != nil {
		err = errors.Join(err, lock.Truncate(1), lock.Close())
	}
	return errors.Join(err, os.RemoveAll(path))
}

// Clean deletes the logins that killed processes or a power loss left readable on
// the disk.
func (l *Lender) Clean() {
	base, err := filepath.Abs(l.dir)
	if err != nil {
		l.report(privateError("find the directory for logins", err))
		return
	}
	l.clean(base)
}

func (l *Lender) clean(base string) {
	entries, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return // nothing was lent yet
	}
	if err != nil {
		l.report(privateError("look for logins of killed processes", err))
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), dirPrefix) {
			continue
		}
		if err := removeLeftover(filepath.Join(base, entry.Name())); err != nil {
			l.report(privateError("delete a login that a killed process has left", err))
		}
	}
}

// removeLeftover deletes a directory unless somebody uses it.
func removeLeftover(path string) error {
	lock, err := os.OpenFile(filepath.Join(path, lockName), os.O_RDWR, 0) // #nosec G304 -- a fixed name in the work directory
	if errors.Is(err, os.ErrNotExist) {
		info, err := os.Stat(path)
		if err != nil || time.Since(info.ModTime()) < maxAge {
			return nil // it was just deleted, or it may be in use
		}
		return os.RemoveAll(path)
	}
	if err != nil {
		return err
	}
	if locked, err := filelock.TryLock(lock); err != nil || !locked {
		return errors.Join(err, lock.Close())
	}
	return discard(path, lock)
}

// readReturned reads what the call left. A file that is gone changes nothing.
func readReturned(path string) ([]byte, error) {
	file, err := os.Open(path) // #nosec G304 -- a fixed name in a directory made for this call
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, privateError("read renewed cookies", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxReturned))
	if err != nil {
		return nil, privateError("read renewed cookies", err)
	}
	return data, nil
}

func (l *Lender) report(err error) {
	if l.onErr != nil {
		l.onErr(err)
	}
}

// privateError leaves the path out of a file system error.
func privateError(action string, err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return fmt.Errorf("%s: %w", action, err)
}
