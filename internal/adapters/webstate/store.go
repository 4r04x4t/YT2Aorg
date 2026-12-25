package webstate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	dirName      = "web"
	loginsName   = "logins"
	sessionsName = "sessions.json"
	serverName   = "server.json"
	lockName     = "server.lock"
	jsonSuffix   = ".json"

	// maxFile bounds what is read from one file.
	maxFile = 1 << 20
	// maxUserLogins is how many unused links one user keeps.
	maxUserLogins = 4
)

// ErrNotPrivate reports a directory that other users can open, or that is not a
// directory of this user.
var ErrNotPrivate = errors.New("the directory is not private")

// Store is the directory of the web interface.
type Store struct {
	path   string
	root   *os.Root
	logger *slog.Logger
}

// Path returns the directory of the web interface below dataDir.
func Path(dataDir string) string { return filepath.Join(dataDir, dirName) }

// Open creates the directory below dataDir if needed and checks that nobody
// else can use it. logger, when set, is told about damaged files.
func Open(dataDir string, logger *slog.Logger) (*Store, error) {
	dir := Path(dataDir)
	if err := os.MkdirAll(dataDir, 0o700); err != nil { // #nosec G703 -- the data directory of this user
		return nil, fmt.Errorf("create %s: %w", dataDir, err)
	}
	if err := makePrivate(dir); err != nil {
		return nil, err
	}
	if err := makePrivate(filepath.Join(dir, loginsName)); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", dir, err)
	}
	return &Store{path: dir, root: root, logger: logger}, nil
}

// Close releases the directory.
func (s *Store) Close() error { return s.root.Close() }

// makePrivate creates dir for this user alone, or checks that it is one. A
// symbolic link is refused.
func makePrivate(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	if !info.IsDir() || !ownedByMe(info) {
		return fmt.Errorf("%w: %s", ErrNotPrivate, dir)
	}
	return nil
}

// SaveLogin implements ports.WebAccessStore.
func (s *Store) SaveLogin(_ context.Context, hash string, login domain.WebLogin) error {
	if !validHash(hash) {
		return errors.New("login link: invalid hash")
	}
	if err := s.write(path.Join(loginsName, hash+jsonSuffix), login); err != nil {
		return err
	}
	return s.pruneLogins(login.UserID, login.CreatedAt)
}

type savedLogin struct {
	name string
	domain.WebLogin
}

// pruneLogins removes links that expired, cannot be read, or are older than the
// newest few of the same user.
func (s *Store) pruneLogins(userID int64, now time.Time) error {
	names, err := s.loginNames()
	if err != nil {
		return err
	}
	var own []savedLogin
	for _, name := range names {
		login := savedLogin{name: name}
		switch err := s.read(name, &login.WebLogin); {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil || !now.Before(login.ExpiresAt):
			err = s.remove(name)
			if err != nil {
				return err
			}
		case login.UserID == userID:
			own = append(own, login)
		}
	}
	slices.SortFunc(own, func(a, b savedLogin) int { return b.CreatedAt.Compare(a.CreatedAt) })
	for _, login := range own[min(maxUserLogins, len(own)):] {
		if err := s.remove(login.name); err != nil {
			return err
		}
	}
	return nil
}

// TakeLogin implements ports.WebAccessStore. The caller that deletes the file
// has the link; reading it is not enough.
func (s *Store) TakeLogin(_ context.Context, hash string) (domain.WebLogin, error) {
	if !validHash(hash) {
		return domain.WebLogin{}, domain.ErrWebLoginInvalid
	}
	name := path.Join(loginsName, hash+jsonSuffix)
	var login domain.WebLogin
	readErr := s.read(name, &login)
	if errors.Is(readErr, fs.ErrNotExist) {
		return domain.WebLogin{}, domain.ErrWebLoginInvalid
	}
	if err := s.root.Remove(name); errors.Is(err, fs.ErrNotExist) {
		return domain.WebLogin{}, domain.ErrWebLoginInvalid
	} else if err != nil {
		return domain.WebLogin{}, fmt.Errorf("use the login link: %w", err)
	}
	if readErr != nil {
		s.warn("a login link could not be read", readErr)
		return domain.WebLogin{}, domain.ErrWebLoginInvalid
	}
	return login, nil
}

// DropLogins implements ports.WebAccessStore.
func (s *Store) DropLogins(context.Context) error {
	names, err := s.loginNames()
	for _, name := range names {
		err = errors.Join(err, s.remove(name))
	}
	return err
}

// loginNames lists the files of all links, unfinished writes included.
func (s *Store) loginNames() ([]string, error) {
	dir, err := s.root.Open(loginsName)
	if err != nil {
		return nil, fmt.Errorf("list login links: %w", err)
	}
	defer func() { _ = dir.Close() }()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, fmt.Errorf("list login links: %w", err)
	}
	for at, name := range names {
		names[at] = path.Join(loginsName, name)
	}
	return names, nil
}

// LoadSessions implements ports.WebAccessStore. A damaged file is kept under
// another name and counts as empty: everybody logs in again.
func (s *Store) LoadSessions(context.Context) (domain.WebSessions, error) {
	var sessions domain.WebSessions
	err := s.read(sessionsName, &sessions)
	switch {
	case err == nil:
		return sessions, nil
	case errors.Is(err, fs.ErrNotExist):
		return domain.WebSessions{}, nil
	case errors.Is(err, errDamaged):
		s.warn("the list of web sessions is damaged; everybody has to log in again", err)
		if err := s.root.Rename(sessionsName, sessionsName+".damaged"); err != nil {
			return domain.WebSessions{}, fmt.Errorf("set the damaged session list aside: %w", err)
		}
		return domain.WebSessions{}, nil
	default:
		return domain.WebSessions{}, err
	}
}

// SaveSessions implements ports.WebAccessStore.
func (s *Store) SaveSessions(_ context.Context, sessions domain.WebSessions) error {
	return s.write(sessionsName, sessions)
}

// DropSessions implements ports.WebAccessStore.
func (s *Store) DropSessions(context.Context) error { return s.remove(sessionsName) }

// errDamaged reports a file whose content makes no sense.
var errDamaged = errors.New("the file is damaged")

func (s *Store) read(name string, value any) error {
	file, err := s.root.Open(name)
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxFile {
		return fmt.Errorf("read %s: %w", name, errDamaged)
	}
	if err := json.NewDecoder(file).Decode(value); err != nil {
		return fmt.Errorf("read %s: %w: %w", name, errDamaged, err)
	}
	return nil
}

// write replaces a file at once: a crash leaves the old or the new content.
func (s *Store) write(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	temporary := name + ".tmp-" + randomName()
	file, err := s.root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	defer func() { _ = s.root.Remove(temporary) }()
	_, err = file.Write(append(data, '\n'))
	err = errors.Join(err, file.Sync(), file.Close())
	if err == nil {
		err = s.root.Rename(temporary, name)
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}

func (s *Store) remove(name string) error {
	if err := s.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete %s: %w", name, err)
	}
	return nil
}

func (s *Store) warn(message string, err error) {
	if s.logger != nil {
		s.logger.Warn(message, "directory", s.path, "error", err)
	}
}

// validHash keeps everything but the hexadecimal form of a SHA-256 out of file
// names.
func validHash(hash string) bool {
	return len(hash) == 64 && strings.Trim(hash, "0123456789abcdef") == ""
}

var _ ports.WebAccessStore = (*Store)(nil)
