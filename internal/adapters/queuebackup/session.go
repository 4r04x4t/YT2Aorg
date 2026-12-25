package queuebackup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Two sessions that go on with the same copy would upload the same videos, and
// each would take the item of the other for its own unfinished one. So the
// directory names the session that works with it, in session.json, and that one
// renews the time in there. Another session may only take over when the time has
// not changed for a while. A session that finds another name there stops before
// it sends its next file.

// DefaultQuiet is how long a session may be silent before others take it for
// gone. A cloud drive may need a minute or more to show a change on another
// computer.
const DefaultQuiet = 5 * time.Minute

// renewals is how often a session shows itself within the quiet time.
const renewals = 5

// owner says who works with the copies.
type owner struct {
	Session   string    `json:"session"`
	Working   bool      `json:"working"`
	RenewedAt time.Time `json:"renewed_at"`
}

// Session returns the name of the queue in the file path. It is made up once and
// kept beside the queue, so a queue on another computer has another name.
func Session(path string) (string, error) {
	path += ".session"
	text, err := os.ReadFile(path) // #nosec G304 -- beside the queue of this user
	if name := strings.TrimSpace(string(text)); err == nil && name != "" {
		return name, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("read the name of the queue: %w", err)
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("name the queue: %w", err)
	}
	name := hex.EncodeToString(random[:])
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("name the queue: %w", err)
	}
	if err := os.WriteFile(path, []byte(name+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("name the queue: %w", err)
	}
	return name, nil
}

// Free waits until no other session works with the copies. When one may, onWait
// is told how long it takes to find out. A session that shows itself meanwhile is
// domain.ErrQueueCopyInUse. mine reports that the copies are those of this queue.
func (d *Drive) Free(ctx context.Context, onWait func(time.Duration)) (mine bool, err error) {
	seen, text, err := d.look(ctx)
	if err != nil {
		return false, err
	}
	if seen.Session == d.Session {
		return true, nil
	}
	left := d.silence(seen, text)
	if left > 0 && onWait != nil {
		onWait(left)
	}
	for until := d.clock().Add(left); d.clock().Before(until); {
		if err := d.pause(ctx, min(until.Sub(d.clock()), d.quiet()/(4*renewals))); err != nil {
			return false, err
		}
		now, changed, err := d.look(ctx)
		switch {
		case err != nil:
			return false, err
		case bytes.Equal(text, changed):
		case len(changed) == 0 || now.Session != "" && !now.Working:
			return false, nil // it has just ended
		default:
			return false, domain.ErrQueueCopyInUse
		}
	}
	return false, nil
}

// Take gives the copies to this session. It comes after Free, and after the
// newest copy was read.
func (d *Drive) Take(ctx context.Context) error {
	_, err := visit(ctx, d, func() (struct{}, error) {
		if err := os.MkdirAll(d.Dir, 0o700); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, d.sign(false)
	})
	if err != nil {
		return fmt.Errorf("use %s for the copy of the queue: %w", d.Dir, err)
	}
	return nil
}

// silence returns how long the session seen must still be silent before it is
// taken for gone. The text of a file that cannot be read says nothing about its
// time.
func (d *Drive) silence(seen owner, text []byte) time.Duration {
	switch {
	case len(text) == 0 || seen.Session != "" && !seen.Working:
		return 0
	case seen.Session == "":
		return d.quiet()
	}
	age := max(d.clock().Sub(seen.RenewedAt), 0) // the clocks of two computers differ
	return max(d.quiet()-age, 0)
}

// look reads session.json. A missing file has no text.
func (d *Drive) look(ctx context.Context) (owner, []byte, error) {
	type sight struct {
		owner owner
		text  []byte
	}
	seen, err := visit(ctx, d, func() (sight, error) {
		found, text, err := d.owner()
		return sight{found, text}, err
	})
	if err != nil {
		return owner{}, nil, fmt.Errorf("look at %s: %w", d.Dir, err)
	}
	return seen.owner, seen.text, nil
}

// owner reads session.json. A file without a name gives an empty owner.
func (d *Drive) owner() (owner, []byte, error) {
	text, err := os.ReadFile(d.ownerPath()) // #nosec G304 -- the user's own directory
	if errors.Is(err, fs.ErrNotExist) {
		return owner{}, nil, nil
	}
	if err != nil {
		return owner{}, nil, err
	}
	var found owner
	if json.Unmarshal(text, &found) != nil {
		found = owner{}
	}
	return found, append([]byte{'\n'}, text...), nil // never empty: the file is there
}

// enter begins the work with the copies, or says why this session must not.
func (d *Drive) enter() error {
	seen, text, err := d.owner()
	if err != nil {
		return err
	}
	if seen.Session != d.Session {
		if d.silence(seen, text) > 0 {
			return domain.ErrQueueCopyInUse
		}
		for slot := range copies {
			if _, err := os.Stat(notePath(d.Dir, slot)); err == nil {
				return domain.ErrQueueCopyTakenOver
			}
		}
	}
	return d.sign(true)
}

// stay fails when another session has taken the copies over. A file that cannot
// be read is no reason to stop.
func (d *Drive) stay() error {
	if seen, _, err := d.owner(); err == nil && seen.Session != "" && seen.Session != d.Session {
		return domain.ErrQueueCopyTakenOver
	}
	return nil
}

// sign writes the name of this session and the time.
func (d *Drive) sign(working bool) error {
	text, err := json.Marshal(owner{Session: d.Session, Working: working, RenewedAt: d.clock().UTC()})
	if err != nil {
		return err
	}
	return overwrite(d.ownerPath(), append(text, '\n'))
}

// Renew shows the other sessions that this one works. domain.ErrQueueCopyTakenOver means that it
// must stop.
func (b *Backup) Renew(ctx context.Context) error { return b.sign(ctx, true) }

// Close tells the other sessions that this one has ended.
func (b *Backup) Close(ctx context.Context) error {
	if err := b.sign(ctx, false); !errors.Is(err, domain.ErrQueueCopyTakenOver) {
		return err
	}
	return nil
}

func (b *Backup) sign(ctx context.Context, working bool) error {
	return b.do(ctx, func() error {
		if err := b.drive.stay(); err != nil {
			return err
		}
		return b.drive.sign(working)
	})
}

// KeepWorking renews until ctx ends, or until another session has taken the
// copies over; then it calls lost.
func (b *Backup) KeepWorking(ctx context.Context, lost func(error)) {
	for b.drive.pause(ctx, b.drive.quiet()/renewals) == nil {
		if err := b.Renew(ctx); errors.Is(err, domain.ErrQueueCopyTakenOver) {
			lost(err)
			return
		}
	}
}

func (d *Drive) ownerPath() string { return filepath.Join(d.Dir, "session.json") }

func (d *Drive) quiet() time.Duration {
	if d.Quiet > 0 {
		return d.Quiet
	}
	return DefaultQuiet
}

func (d *Drive) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

func (d *Drive) pause(ctx context.Context, length time.Duration) error {
	if d.wait != nil {
		return d.wait(ctx, length)
	}
	timer := time.NewTimer(length)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
