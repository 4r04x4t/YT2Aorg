package privatestore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// draftPrefix marks what is being written or deleted. Items never start with
	// a dot.
	draftPrefix = ".new-"
	// draftAge is when a draft is what a killed process left.
	draftAge = 24 * time.Hour
)

// Store is the private folder. It implements ports.PrivateStore and is safe for
// concurrent use.
type Store struct {
	dir string
	// mu guards changes to the manifests.
	mu sync.Mutex
}

var _ ports.PrivateStore = (*Store)(nil)

// New returns the private folder at dir. It is created when something is kept.
func New(dir string) *Store { return &Store{dir: dir} }

// Has implements ports.PrivateStore.
func (s *Store) Has(_ context.Context, identifier string) (bool, error) {
	_, err := s.read(identifier)
	if errors.Is(err, domain.ErrKeptItemNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Kept implements ports.PrivateStore.
func (s *Store) Kept(_ context.Context, identifier string) (domain.KeptItem, error) {
	return s.read(identifier)
}

func (s *Store) read(identifier string) (domain.KeptItem, error) {
	root, dir, err := s.open()
	if err != nil {
		return domain.KeptItem{}, err
	}
	defer func() { _ = root.Close() }()
	m, err := s.load(root, identifier)
	if err != nil {
		return domain.KeptItem{}, err
	}
	if m.Recording {
		return domain.KeptItem{}, fmt.Errorf("%w: %s is still being recorded", domain.ErrKeptItemNotFound, identifier)
	}
	return m.item(dir), nil
}

// KeptItems implements ports.PrivateStore.
func (s *Store) KeptItems(ctx context.Context) ([]domain.KeptItem, error) {
	root, _, err := s.open()
	if errors.Is(err, domain.ErrKeptItemNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("list kept items: %w", err)
	}
	var (
		items   []domain.KeptItem
		damaged error
	)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() || !identifierPattern.MatchString(entry.Name()) {
			continue
		}
		switch item, err := s.read(entry.Name()); {
		case errors.Is(err, domain.ErrKeptItemNotFound): // being recorded or deleted
		case err != nil:
			damaged = errors.Join(damaged, err)
		default:
			items = append(items, item)
		}
	}
	slices.SortStableFunc(items, func(a, b domain.KeptItem) int { return b.CapturedAt.Compare(a.CapturedAt) })
	return items, damaged
}

// Keep implements ports.PrivateStore.
func (s *Store) Keep(ctx context.Context, item domain.KeptItem) error {
	if err := check(item.Item); err != nil {
		return err
	}
	root, err := s.create()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	s.removeDrafts(root)
	switch m, err := s.load(root, item.Identifier); {
	case err == nil && m.Recording && len(m.Files) == 0:
		// A live recording that never got a segment is not in the way.
		if err := root.RemoveAll(item.Identifier); err != nil {
			return err
		}
	case err == nil:
		return same(ctx, m, item.Files)
	case !errors.Is(err, domain.ErrKeptItemNotFound):
		return err
	}
	draft, err := draftName()
	if err != nil {
		return err
	}
	defer func() { _ = root.RemoveAll(draft) }()
	files, err := s.take(ctx, root, draft, item.Files)
	if err != nil {
		return err
	}
	m := describe(item, files)
	if err := m.save(root, draft); err != nil {
		return err
	}
	if err := root.Rename(draft, item.Identifier); err != nil {
		// Another worker may have kept the same video in the meantime.
		if other, loadErr := s.load(root, item.Identifier); loadErr == nil {
			return same(ctx, other, item.Files)
		}
		return fmt.Errorf("keep %s: %w", item.Identifier, err)
	}
	return nil
}

// Verify implements ports.PrivateStore.
func (s *Store) Verify(ctx context.Context, identifier string) error {
	root, _, err := s.open()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	m, err := s.load(root, identifier)
	if err != nil {
		return err
	}
	for _, file := range m.Files {
		sum, size, err := checksum(ctx, filepath.Join(root.Name(), identifier, filesDir, filepath.FromSlash(file.Name)))
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			return fmt.Errorf("%w: %s, file %s: %w", domain.ErrKeptItemDamaged, identifier, file.Name, err)
		case sum != file.SHA256 || size != file.Size:
			return fmt.Errorf("%w: %s, file %s", domain.ErrKeptItemDamaged, identifier, file.Name)
		}
	}
	return nil
}

// NotePublishing implements ports.PrivateStore.
func (s *Store) NotePublishing(_ context.Context, identifier string, at time.Time) error {
	return s.change(identifier, func(_ *os.Root, m *manifest) error {
		if m.Recording {
			return domain.ErrKeptItemNotFound
		}
		m.PublishingSince = at.UTC()
		return nil
	})
}

// Forget implements ports.PrivateStore. The item disappears in one step, before
// its files are deleted.
func (s *Store) Forget(_ context.Context, identifier string) error {
	root, _, err := s.open()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !identifierPattern.MatchString(identifier) {
		return domain.ErrKeptItemNotFound
	}
	draft, err := draftName()
	if err != nil {
		return err
	}
	if err := root.Rename(identifier, draft); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return domain.ErrKeptItemNotFound
		}
		return fmt.Errorf("remove kept item %s: %w", identifier, err)
	}
	if err := root.RemoveAll(draft); err != nil {
		return fmt.Errorf("remove kept item %s: %w", identifier, err)
	}
	return nil
}

// change rewrites the manifest of an item.
func (s *Store) change(identifier string, edit func(*os.Root, *manifest) error) error {
	root, _, err := s.open()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.load(root, identifier)
	if err != nil {
		return err
	}
	if err := edit(root, &m); err != nil {
		return err
	}
	return m.save(root, identifier)
}

// open opens the folder. Without one there are no items.
func (s *Store) open() (*os.Root, string, error) {
	dir, err := filepath.Abs(s.dir)
	if err != nil {
		return nil, "", fmt.Errorf("find private folder: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", domain.ErrKeptItemNotFound
	}
	if err != nil {
		return nil, "", fmt.Errorf("open private folder: %w", err)
	}
	return root, dir, nil
}

func (s *Store) create() (*os.Root, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("create private folder: %w", err)
	}
	root, _, err := s.open()
	return root, err
}

// removeDrafts deletes what killed processes left.
func (s *Store) removeDrafts(root *os.Root) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err == nil && strings.HasPrefix(entry.Name(), draftPrefix) && time.Since(info.ModTime()) > draftAge {
			_ = root.RemoveAll(entry.Name()) // the next item tries again
		}
	}
}

func check(item domain.Item) error {
	if !identifierPattern.MatchString(item.Identifier) {
		return fmt.Errorf("%q cannot be the name of a kept item", item.Identifier)
	}
	if len(item.Files) == 0 {
		return fmt.Errorf("kept item %s has no files", item.Identifier)
	}
	names := map[string]bool{}
	for _, file := range item.Files {
		if !validName(file.Name) || names[file.Name] {
			return fmt.Errorf("kept item %s: file name %q cannot be used", item.Identifier, file.Name)
		}
		names[file.Name] = true
	}
	return nil
}

// same compares files with those of an item that is already there.
func same(ctx context.Context, m manifest, files []domain.File) error {
	for _, file := range files {
		kept, found := m.find(file.Name)
		if found {
			sum, size, err := checksum(ctx, file.Path)
			if err != nil {
				return err
			}
			found = kept.SHA256 == sum && kept.Size == size
		}
		if !found {
			return fmt.Errorf("%w: kept item %s, file %s", domain.ErrRemoteFileDiffers, m.Identifier, file.Name)
		}
	}
	return nil
}

// take puts files into dir, which is relative to root.
func (s *Store) take(ctx context.Context, root *os.Root, dir string, files []domain.File) ([]entry, error) {
	entries := make([]entry, 0, len(files))
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		taken, err := s.takeFile(ctx, root, path.Join(dir, filesDir, file.Name), file)
		if err != nil {
			return nil, fmt.Errorf("keep file %s: %w", file.Name, err)
		}
		entries = append(entries, taken)
	}
	return entries, nil
}

// takeFile stores one file under target. On the same disk it becomes a second
// name for the file, which costs no space and no time.
func (s *Store) takeFile(ctx context.Context, root *os.Root, target string, file domain.File) (entry, error) {
	info, err := os.Lstat(file.Path)
	switch {
	case err != nil:
		return entry{}, err
	case !info.Mode().IsRegular():
		return entry{}, errors.New("it is not a regular file")
	case info.Size() != file.Size:
		return entry{}, fmt.Errorf("it has %d bytes instead of %d", info.Size(), file.Size)
	}
	if err := root.MkdirAll(path.Dir(target), 0o700); err != nil {
		return entry{}, err
	}
	if err := os.Link(file.Path, filepath.Join(root.Name(), filepath.FromSlash(target))); err != nil {
		if err := copyFile(ctx, root, target, file.Path); err != nil {
			return entry{}, err
		}
	}
	if err := root.Chmod(target, 0o600); err != nil {
		return entry{}, err
	}
	sum, size, err := checksum(ctx, filepath.Join(root.Name(), filepath.FromSlash(target)))
	if err != nil {
		return entry{}, err
	}
	if size != file.Size {
		return entry{}, fmt.Errorf("%d of %d bytes were stored", size, file.Size)
	}
	return entry{Name: file.Name, Size: size, SHA256: sum}, nil
}

func copyFile(ctx context.Context, root *os.Root, target, source string) error {
	in, err := os.Open(source) // #nosec G304 -- a file of the finished download
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, &stoppable{ctx, in})
	return errors.Join(copyErr, out.Sync(), out.Close())
}

func checksum(ctx context.Context, name string) (sum string, size int64, err error) {
	file, err := os.Open(name) // #nosec G304 -- a file of the item or of the finished download
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if size, err = io.Copy(hash, &stoppable{ctx, file}); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}

// stoppable ends a long copy when its context ends.
type stoppable struct {
	ctx    context.Context
	reader io.Reader
}

// Read implements io.Reader.
func (s *stoppable) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.reader.Read(p)
}

func draftName() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("name a draft: %w", err)
	}
	return draftPrefix + hex.EncodeToString(raw[:]), nil
}
