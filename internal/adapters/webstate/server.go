package webstate

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const (
	// lockTries times lockPause is how long a starting server waits for the lock:
	// a command that looks whether a server runs holds it for a moment.
	lockTries = 20
	lockPause = 50 * time.Millisecond
	// announceTries times lockPause is how long a command waits for a server that
	// has just started.
	announceTries = 100
)

var (
	// ErrRunning reports that another server offers its web interface for the same
	// data directory.
	ErrRunning = errors.New("another server already offers the web interface for this data directory")
	// ErrNotRunning reports that no server with a web interface runs.
	ErrNotRunning = errors.New("no server with a web interface is running")
)

// Server tells other commands on this computer how to reach the running web
// interface. It holds no secret.
type Server struct {
	// Listen is the address the server listens on.
	Listen string `json:"listen"`
	// Base is the address that a login link starts with.
	Base string `json:"base"`
	// Public reports that Base works from other computers, too.
	Public bool `json:"public"`
	// LoginSeconds is how long a login link works.
	LoginSeconds int       `json:"login_seconds"`
	StartedAt    time.Time `json:"started_at"`
}

// Lock makes this process the one server of the directory until release is
// called or the process ends, however it ends. The error is ErrRunning when
// there is another one. A description that an earlier server left is deleted.
func (s *Store) Lock(ctx context.Context) (release func(), err error) {
	file, err := s.root.OpenFile(lockName, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", lockName, err)
	}
	for try := 1; ; try++ {
		locked, err := lockFile(file, true)
		switch {
		case err != nil:
			return nil, errors.Join(fmt.Errorf("lock %s: %w", lockName, err), file.Close())
		case locked:
			if err := s.remove(serverName); err != nil {
				return nil, errors.Join(err, file.Close())
			}
			return func() { _ = errors.Join(unlockFile(file), file.Close()) }, nil
		case try == lockTries:
			return nil, errors.Join(ErrRunning, file.Close())
		}
		if err := pause(ctx); err != nil {
			return nil, errors.Join(err, file.Close())
		}
	}
}

// Announce describes the running server. Only the holder of the lock may call
// it.
func (s *Store) Announce(server Server) error { return s.write(serverName, server) }

// Free reports whether no server holds the lock.
func (s *Store) Free() (bool, error) {
	file, err := s.root.OpenFile(lockName, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return false, fmt.Errorf("open %s: %w", lockName, err)
	}
	defer func() { _ = file.Close() }()
	locked, err := lockFile(file, false)
	if err != nil {
		return false, fmt.Errorf("lock %s: %w", lockName, err)
	}
	if locked {
		return true, unlockFile(file)
	}
	return false, nil
}

// Running returns the description of the running server, or ErrNotRunning. Only
// the lock counts, because a crashed server leaves its description behind.
func (s *Store) Running(ctx context.Context) (Server, error) {
	for try := 1; ; try++ {
		free, err := s.Free()
		if err != nil {
			return Server{}, err
		}
		if free {
			return Server{}, ErrNotRunning
		}
		var server Server
		err = s.read(serverName, &server)
		if err == nil || !errors.Is(err, fs.ErrNotExist) {
			return server, err
		}
		if try == announceTries {
			return Server{}, ErrNotRunning
		}
		if err := pause(ctx); err != nil {
			return Server{}, err
		}
	}
}

// Exists reports whether the web interface was ever used with dataDir.
func Exists(dataDir string) bool {
	_, err := os.Lstat(filepath.Join(Path(dataDir), lockName))
	return err == nil
}

func pause(ctx context.Context) error {
	timer := time.NewTimer(lockPause)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// randomName makes the name of an unfinished file unique.
func randomName() string { return rand.Text() }
