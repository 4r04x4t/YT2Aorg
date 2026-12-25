// Package queuebackup keeps copies of the job queue in a directory where the
// queue itself cannot live, such as a mounted cloud drive. SQLite needs locks
// and an order of writes that such a directory does not promise.
//
// There are two copies, and they are written in turn. A computer that vanishes
// in the middle of one, as a Google Colab machine may at any moment, leaves the
// other. Each copy has a note with its checksum, so a broken one is recognised.
//
// Only one session at a time may work with the copies, see session.go.
package queuebackup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// copies is how many copies there are in a directory.
const copies = 2

// patience is how long one visit to the directory may take. A drive that hangs
// must not hold up an upload.
const patience = 30 * time.Second

// errBusy reports that the directory does not answer, or still works on what was
// asked before.
var errBusy = errors.New("the directory does not answer")

// Drive is a directory with copies of a job queue, seen from one session.
type Drive struct {
	Dir string
	// Session names the queue of this computer, see Session.
	Session string
	// Quiet is how long a session may be silent before the others take it for
	// gone; 0 means DefaultQuiet.
	Quiet time.Duration

	// Replaceable for tests.
	patience time.Duration
	now      func() time.Time
	wait     func(context.Context, time.Duration) error
}

// Copy is one complete copy of a queue.
type Copy struct {
	SavedAt time.Time
	number  int64
	content []byte
}

// note describes one copy in the directory.
type note struct {
	// Number grows with every copy, so the highest is the newest.
	Number  int64     `json:"number"`
	SHA256  string    `json:"sha256"`
	SavedAt time.Time `json:"saved_at"`
	// Session is the one that made the copy.
	Session string `json:"session"`
}

// Newest returns the newest complete copy. The error is domain.ErrNoQueueCopy
// when there is none, and domain.ErrQueueCopyDamaged when every one is broken.
func (d *Drive) Newest(ctx context.Context) (Copy, error) {
	return visit(ctx, d, func() (Copy, error) {
		var (
			newest Copy
			broken error
		)
		for slot := range copies {
			found, content, err := load(d.Dir, slot)
			switch {
			case errors.Is(err, fs.ErrNotExist):
			case err != nil:
				broken = errors.Join(broken, err)
			case found.Number > newest.number:
				newest = Copy{SavedAt: found.SavedAt, number: found.Number, content: content}
			}
		}
		switch {
		case newest.number > 0:
			return newest, nil
		case broken != nil:
			return Copy{}, fmt.Errorf("%w: %w", domain.ErrQueueCopyDamaged, broken)
		}
		return Copy{}, fmt.Errorf("%w in %s", domain.ErrNoQueueCopy, d.Dir)
	})
}

// WriteTo writes the queue to path, which must not exist.
func (c Copy) WriteTo(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("restore the job queue: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- the queue of this user
	if err != nil {
		return fmt.Errorf("restore the job queue: %w", err)
	}
	_, err = file.Write(c.content)
	if err := errors.Join(err, file.Close()); err != nil {
		return errors.Join(fmt.Errorf("restore the job queue: %w", err), os.Remove(path))
	}
	return nil
}

// Backup writes the copies of a session that works.
type Backup struct {
	drive    *Drive
	snapshot func(ctx context.Context, path string) error

	mu sync.Mutex
	// number is that of the newest copy that was written completely. The writer
	// changes it before it closes busy.
	number int64
	busy   chan struct{} // closed when the latest visit has ended
}

// Open begins the work of the session. What snapshot puts into a file is what is
// copied. The directory is created when it is missing. The error is domain.ErrQueueCopyInUse
// while another session works, and domain.ErrQueueCopyTakenOver when the newest copy is not of
// this queue and was not read by it.
func (d *Drive) Open(ctx context.Context, snapshot func(ctx context.Context, path string) error) (*Backup, error) {
	b := &Backup{drive: d, snapshot: snapshot, busy: make(chan struct{})}
	close(b.busy)
	err := b.do(ctx, func() error {
		if err := os.MkdirAll(d.Dir, 0o700); err != nil {
			return err
		}
		if err := d.enter(); err != nil {
			return err
		}
		b.number = lastNumber(d.Dir)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("use %s for the copy of the queue: %w", d.Dir, err)
	}
	return b, nil
}

// lastNumber returns the number after which the next copy does not replace the
// only good one.
func lastNumber(dir string) int64 {
	var last, good int64
	for slot := range copies {
		if found, err := readNote(dir, slot); err == nil {
			last = max(last, found.Number)
		}
		if found, _, err := load(dir, slot); err == nil {
			good = max(good, found.Number)
		}
	}
	if good > 0 && (last+1-good)%copies == 0 {
		last++
	}
	return last
}

// Save writes the queue as it is now over the older copy. domain.ErrQueueCopyTakenOver means that
// another session works with the copies now, so this one must stop.
func (b *Backup) Save(ctx context.Context) error {
	content, err := b.read(ctx)
	if err != nil {
		return fmt.Errorf("copy the job queue: %w", err)
	}
	err = b.do(ctx, func() error {
		if err := b.drive.stay(); err != nil {
			return err
		}
		// A copy that fails leaves the number, so the next one goes to the same
		// place and spares the good one.
		if err := write(b.drive.Dir, b.number+1, b.drive.Session, content); err != nil {
			return err
		}
		b.number++
		return nil
	})
	if err != nil {
		return fmt.Errorf("copy the job queue to %s: %w", b.drive.Dir, err)
	}
	return nil
}

// do runs work, which uses the directory. After the patience is over, work goes
// on in the background, because nothing can stop a system call that hangs, and
// further calls fail until it has ended.
func (b *Backup) do(ctx context.Context, work func() error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.busy:
	default: // it was waited for once
		return errBusy
	}
	ended := make(chan struct{})
	b.busy = ended
	_, err := visit(ctx, b.drive, func() (struct{}, error) {
		defer close(ended)
		return struct{}{}, work()
	})
	return err
}

// visit returns the result of work, or errBusy when that takes too long.
func visit[T any](ctx context.Context, d *Drive, work func() (T, error)) (T, error) {
	limit := d.patience
	if limit == 0 {
		limit = patience
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	type answer struct {
		value T
		err   error
	}
	answered := make(chan answer, 1)
	go func() {
		value, err := work()
		answered <- answer{value, err}
	}()
	select {
	case got := <-answered:
		return got.value, got.err
	case <-ctx.Done():
		var none T
		return none, fmt.Errorf("%w: %w", errBusy, ctx.Err())
	}
}

// read returns a snapshot. SQLite writes it on a local disk.
func (b *Backup) read(ctx context.Context) ([]byte, error) {
	local, err := os.MkdirTemp("", "yt2aorg-queue-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(local) }()
	path := filepath.Join(local, "jobs.sqlite")
	if err := b.snapshot(ctx, path); err != nil {
		return nil, err
	}
	return os.ReadFile(path) // #nosec G304 -- written above
}

// write replaces one copy. The note comes last: until it is there, the
// checksum of the old note does not match, and the other copy counts.
func write(dir string, number int64, session string, content []byte) error {
	slot := int(number % copies)
	if err := overwrite(copyPath(dir, slot), content); err != nil {
		return err
	}
	sum := sha256.Sum256(content)
	text, err := json.Marshal(note{
		Number: number, SHA256: hex.EncodeToString(sum[:]), SavedAt: time.Now().UTC(), Session: session,
	})
	if err != nil {
		return err
	}
	return overwrite(notePath(dir, slot), append(text, '\n'))
}

// overwrite replaces the content of a file in its place. A full disk then has
// room for everything that has not grown.
func overwrite(path string, content []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600) // #nosec G304 -- the user's own directory
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if err == nil {
		err = file.Truncate(int64(len(content)))
	}
	return errors.Join(err, file.Close())
}

// load reads one copy and compares it with its note.
func load(dir string, slot int) (note, []byte, error) {
	found, err := readNote(dir, slot)
	if err != nil {
		return note{}, nil, err
	}
	content, err := os.ReadFile(copyPath(dir, slot)) // #nosec G304 -- the user's own directory
	if err != nil {
		return note{}, nil, fmt.Errorf("%s: %w", notePath(dir, slot), withoutCause(err))
	}
	if sum := sha256.Sum256(content); hex.EncodeToString(sum[:]) != found.SHA256 {
		return note{}, nil, fmt.Errorf("%s is incomplete", copyPath(dir, slot))
	}
	return found, content, nil
}

// withoutCause keeps the text of err only. A note whose copy is missing is
// damage, and not the same as no note.
func withoutCause(err error) error { return errors.New(err.Error()) }

func readNote(dir string, slot int) (note, error) {
	text, err := os.ReadFile(notePath(dir, slot)) // #nosec G304 -- the user's own directory
	if err != nil {
		return note{}, err
	}
	var found note
	if err := json.Unmarshal(text, &found); err != nil {
		return note{}, fmt.Errorf("%s: %w", notePath(dir, slot), err)
	}
	return found, nil
}

func copyPath(dir string, slot int) string {
	return filepath.Join(dir, fmt.Sprintf("queue-%d.sqlite", slot+1))
}

func notePath(dir string, slot int) string {
	return filepath.Join(dir, fmt.Sprintf("queue-%d.json", slot+1))
}
