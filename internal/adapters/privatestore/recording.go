package privatestore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// recordedExt is the container of recorded segments.
const recordedExt = ".mkv"

// recording is one item that grows while its stream is recorded.
type recording struct {
	store *Store
	about domain.KeptItem
}

// Recording implements ports.PrivateStore.
func (s *Store) Recording(about domain.KeptItem) ports.PrivateRecording {
	return &recording{store: s, about: about}
}

// Begun implements ports.PrivateRecording.
func (r *recording) Begun(context.Context) (bool, error) {
	_, err := r.load()
	if errors.Is(err, domain.ErrKeptItemNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Find implements ports.Archive. A recording without a segment is no item yet.
func (r *recording) Find(context.Context, domain.Info) (domain.ExistingItem, bool, error) {
	m, err := r.load()
	if errors.Is(err, domain.ErrKeptItemNotFound) || err == nil && m.Recording && len(m.Files) == 0 {
		return domain.ExistingItem{}, false, nil
	}
	if err != nil {
		return domain.ExistingItem{}, false, err
	}
	existing := domain.ExistingItem{Identifier: m.Identifier}
	for _, file := range m.Files {
		existing.Files = append(existing.Files, file.Name)
		existing.Originals = append(existing.Originals, domain.ArchivedFile{Name: file.Name, Size: file.Size})
		existing.HasMedia = existing.HasMedia || strings.EqualFold(path.Ext(file.Name), recordedExt)
	}
	return existing, true, nil
}

// Item returns the item of the recording, as archive.org does for an identifier.
func (r *recording) Item(ctx context.Context, identifier string) (domain.ExistingItem, bool, error) {
	if identifier != r.about.Identifier {
		return domain.ExistingItem{}, false, nil
	}
	return r.Find(ctx, domain.Info{})
}

// Upload implements ports.Archive: it creates the item with its first files.
func (r *recording) Upload(ctx context.Context, item domain.Item) error {
	if err := r.check(item); err != nil {
		return err
	}
	if err := r.begin(item.Metadata); err != nil {
		return err
	}
	return r.Append(ctx, item)
}

// Begin implements ports.PrivateRecording.
func (r *recording) Begin(context.Context) error {
	return r.begin(r.about.Metadata)
}

func (r *recording) begin(metadata domain.Metadata) error {
	identifier := r.about.Identifier
	if !identifierPattern.MatchString(identifier) {
		return fmt.Errorf("%q cannot be the name of a kept item", identifier)
	}
	root, err := r.store.create()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	m, err := r.store.load(root, identifier)
	switch {
	case err == nil && (!m.Recording || len(m.Files) > 0):
		return nil
	case err != nil && !errors.Is(err, domain.ErrKeptItemNotFound):
		return fmt.Errorf("keep recording %s: %w", identifier, err)
	}
	about := r.about
	about.Item = domain.Item{Identifier: identifier, Metadata: metadata}
	m = describe(about, nil)
	m.Recording = true
	if err := root.MkdirAll(path.Join(identifier, filesDir), 0o700); err != nil {
		return fmt.Errorf("keep recording %s: %w", identifier, err)
	}
	if err := m.save(root, identifier); err != nil {
		return fmt.Errorf("keep recording %s: %w", identifier, err)
	}
	return nil
}

// Append implements ports.Archive.
func (r *recording) Append(ctx context.Context, item domain.Item) error {
	if err := r.check(item); err != nil {
		return err
	}
	return r.store.change(item.Identifier, func(root *os.Root, m *manifest) error {
		if !m.Recording {
			return same(ctx, *m, item.Files)
		}
		for _, file := range item.Files {
			if _, known := m.find(file.Name); known {
				if err := same(ctx, *m, []domain.File{file}); err != nil {
					return err
				}
				continue
			}
			// A file without an entry was left by a run that was stopped here.
			target := path.Join(m.Identifier, filesDir, file.Name)
			if err := root.RemoveAll(target); err != nil {
				return err
			}
			taken, err := r.store.takeFile(ctx, root, target, file)
			if err != nil {
				return fmt.Errorf("keep file %s: %w", file.Name, err)
			}
			m.Files = append(m.Files, taken)
		}
		return nil
	})
}

// Present implements ports.Archive.
func (r *recording) Present(ctx context.Context, item domain.Item) (bool, error) {
	if err := r.check(item); err != nil {
		return false, err
	}
	m, err := r.load()
	if errors.Is(err, domain.ErrKeptItemNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, file := range item.Files {
		if _, known := m.find(file.Name); !known {
			return false, nil
		}
	}
	return true, same(ctx, m, item.Files)
}

// Verify implements ports.Archive. It looks at the stored files themselves.
func (r *recording) Verify(ctx context.Context, item domain.Item) error {
	present, err := r.Present(ctx, item)
	if err != nil {
		return err
	}
	if !present {
		return fmt.Errorf("kept item %s lacks a file", item.Identifier)
	}
	root, dir, err := r.store.open()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	m, err := r.load()
	if err != nil {
		return err
	}
	for _, file := range m.item(dir).Files {
		if _, wanted := (manifest{Files: names(item.Files)}).find(file.Name); !wanted {
			continue
		}
		kept, _ := m.find(file.Name)
		sum, _, err := checksum(ctx, file.Path)
		if err != nil {
			return fmt.Errorf("verify kept file %s: %w", file.Name, err)
		}
		if sum != kept.SHA256 {
			return fmt.Errorf("kept file %s is damaged", file.Name)
		}
	}
	return nil
}

func names(files []domain.File) []entry {
	entries := make([]entry, len(files))
	for i, file := range files {
		entries[i].Name = file.Name
	}
	return entries
}

// Finish implements ports.PrivateRecording.
func (r *recording) Finish(context.Context) error {
	return r.store.change(r.about.Identifier, func(_ *os.Root, m *manifest) error {
		m.Recording = false
		return nil
	})
}

func (r *recording) load() (manifest, error) {
	root, _, err := r.store.open()
	if err != nil {
		return manifest{}, err
	}
	defer func() { _ = root.Close() }()
	return r.store.load(root, r.about.Identifier)
}

func (r *recording) check(item domain.Item) error {
	if item.Identifier != r.about.Identifier {
		return fmt.Errorf("recording %s cannot write to item %s", r.about.Identifier, item.Identifier)
	}
	return check(item)
}
