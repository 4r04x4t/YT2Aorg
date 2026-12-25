package queuebackup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// clock is the time that all sessions of a test share. While one waits, during
// happens.
type clock struct {
	at     time.Time
	during func()
}

func (c *clock) now() time.Time { return c.at }

func (c *clock) wait(ctx context.Context, length time.Duration) error {
	c.at = c.at.Add(length)
	if c.during != nil {
		c.during()
	}
	return ctx.Err()
}

// session is one computer that uses dir.
func (c *clock) session(dir, name string) *Drive {
	return &Drive{Dir: dir, Session: name, now: c.now, wait: c.wait}
}

func (c *clock) open(t *testing.T, d *Drive) *Backup {
	t.Helper()
	b, err := d.Open(t.Context(), (&queue{content: "queue of " + d.Session}).snapshot)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newClock() *clock {
	return &clock{at: time.Date(2026, time.December, 23, 18, 0, 0, 0, time.UTC)}
}

// The user opens the notebook again while the first session still uploads.
func TestFreeFindsASessionThatWorks(t *testing.T) {
	t.Parallel()
	c, dir := newClock(), t.TempDir()
	first := c.open(t, c.session(dir, "first"))
	second := c.session(dir, "second")

	if _, err := second.Open(t.Context(), nil); !errors.Is(err, domain.ErrQueueCopyInUse) {
		t.Errorf("Open() = %v, want ErrQueueCopyInUse", err)
	}
	began, told := c.at, time.Duration(0)
	c.during = func() {
		if c.at.Sub(began) >= time.Minute {
			c.during = nil
			if err := first.Renew(t.Context()); err != nil {
				t.Error(err)
			}
		}
	}
	mine, err := second.Free(t.Context(), func(left time.Duration) { told = left })
	if mine || !errors.Is(err, domain.ErrQueueCopyInUse) || told != DefaultQuiet {
		t.Errorf("Free() = %t, %v after being told to wait %s", mine, err, told)
	}
	if spent := c.at.Sub(began); spent > 2*time.Minute {
		t.Errorf("it took %s to see the renewal", spent)
	}
	// The first session has noticed nothing.
	if err := first.Save(t.Context()); err != nil {
		t.Error(err)
	}
}

// Google has taken the first machine away. Nobody renews the time any more.
func TestFreeTakesOverFromASessionThatIsGone(t *testing.T) {
	t.Parallel()
	c, dir := newClock(), t.TempDir()
	first := c.open(t, c.session(dir, "first"))
	if err := first.Save(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.at = c.at.Add(3 * time.Minute) // the installation on the next machine
	second, began := c.session(dir, "second"), c.at
	if mine, err := second.Free(t.Context(), nil); mine || err != nil {
		t.Fatalf("Free() = %t, %v", mine, err)
	}
	if spent := c.at.Sub(began); spent != DefaultQuiet-3*time.Minute {
		t.Errorf("waited %s, want the rest of the quiet time", spent)
	}
	// Until the copy was read, this queue must not replace it.
	if _, err := second.Open(t.Context(), nil); !errors.Is(err, domain.ErrQueueCopyTakenOver) {
		t.Errorf("Open() = %v, want ErrQueueCopyTakenOver", err)
	}
	if err := second.Take(t.Context()); err != nil {
		t.Fatal(err)
	}
	if mine, err := second.Free(t.Context(), nil); !mine || err != nil {
		t.Errorf("Free() = %t, %v after Take()", mine, err)
	}
	if err := c.open(t, second).Save(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantRestored(t, dir, "queue of second")

	// The first one was only cut off from the network. It must stop before its
	// next file and leave everything as it is.
	for what, err := range map[string]error{"Save": first.Save(t.Context()), "Renew": first.Renew(t.Context())} {
		if !errors.Is(err, domain.ErrQueueCopyTakenOver) {
			t.Errorf("%s() = %v, want ErrQueueCopyTakenOver", what, err)
		}
	}
	if err := first.Close(t.Context()); err != nil {
		t.Errorf("Close() = %v", err)
	}
	wantRestored(t, dir, "queue of second")
	if _, err := first.drive.Open(t.Context(), nil); !errors.Is(err, domain.ErrQueueCopyInUse) {
		t.Errorf("the first session begins again: %v, want ErrQueueCopyInUse", err)
	}
}

func TestSessionThatEndedIsNotWaitedFor(t *testing.T) {
	t.Parallel()
	c, dir := newClock(), t.TempDir()
	if err := c.open(t, c.session(dir, "first")).Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	began := c.at
	if _, err := c.session(dir, "second").Free(t.Context(), nil); err != nil || c.at != began {
		t.Errorf("Free() = %v after %s", err, c.at.Sub(began))
	}
	// It ends while the next one waits.
	third := c.open(t, c.session(dir, "third"))
	c.during = func() {
		c.during = nil
		if err := third.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}
	if _, err := c.session(dir, "second").Free(t.Context(), nil); err != nil || c.at.Sub(began) > time.Minute {
		t.Errorf("Free() = %v after %s", err, c.at.Sub(began))
	}
}

// A full drive may leave session.json empty. That proves neither that somebody
// works nor that nobody does.
func TestFreeWithABrokenSessionFile(t *testing.T) {
	t.Parallel()
	c, dir := newClock(), t.TempDir()
	path := filepath.Join(dir, "session.json")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d, began := c.session(dir, "second"), c.at
	if _, err := d.Free(t.Context(), nil); err != nil || c.at.Sub(began) != DefaultQuiet {
		t.Errorf("Free() = %v after %s", err, c.at.Sub(began))
	}
	c.during = func() {
		if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
			t.Error(err)
		}
	}
	if _, err := d.Free(t.Context(), nil); !errors.Is(err, domain.ErrQueueCopyInUse) {
		t.Errorf("Free() = %v although somebody writes there", err)
	}
	if err := (&Backup{drive: d}).drive.stay(); err != nil {
		t.Errorf("a file that cannot be read stops the session: %v", err)
	}
}

func TestFreeCanBeStopped(t *testing.T) {
	t.Parallel()
	c, dir := newClock(), t.TempDir()
	c.open(t, c.session(dir, "first"))
	ctx, cancel := context.WithCancel(t.Context())
	if _, err := c.session(dir, "second").Free(ctx, func(time.Duration) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Errorf("Free() = %v", err)
	}
}

func TestKeepWorking(t *testing.T) {
	t.Parallel()
	c, dir := newClock(), t.TempDir()
	first := c.open(t, c.session(dir, "first"))
	began, renewed := c.at, 0
	c.during = func() {
		renewed++
		if c.at.Sub(began) > 2*DefaultQuiet {
			if err := c.session(dir, "second").Take(t.Context()); err != nil {
				t.Error(err)
			}
		}
	}
	var lost error
	first.KeepWorking(t.Context(), func(err error) { lost = err })
	if !errors.Is(lost, domain.ErrQueueCopyTakenOver) || renewed < 2*renewals {
		t.Errorf("lost = %v after %d renewals", lost, renewed)
	}
}

func TestSessionKeepsItsName(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "data", "jobs.sqlite")
	first, err := Session(path)
	if err != nil || len(first) != 32 {
		t.Fatalf("Session() = %q, %v", first, err)
	}
	if again, err := Session(path); err != nil || again != first {
		t.Errorf("Session() = %q, %v; want %q again", again, err, first)
	}
	if other, err := Session(filepath.Join(t.TempDir(), "jobs.sqlite")); err != nil || other == first {
		t.Errorf("another queue is called %q, %v", other, err)
	}
	if err := os.Mkdir(filepath.Join(t.TempDir(), "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "q.session"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Session(filepath.Join(dir, "q")); err == nil {
		t.Error("a name that cannot be read was replaced")
	}
}
