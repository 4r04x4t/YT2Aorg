package privatestore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	manifestName    = "item.json"
	filesDir        = "files"
	manifestVersion = 1
	maxManifest     = 16 << 20
)

// identifierPattern is what archive.org accepts, and what is a safe name.
var identifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$`)

// manifest is the content of item.json.
type manifest struct {
	Version         int             `json:"version"`
	Identifier      string          `json:"identifier"`
	Title           string          `json:"title"`
	URL             string          `json:"url"`
	Site            string          `json:"site"`
	VideoID         string          `json:"video_id"`
	Extractor       string          `json:"extractor"`
	ChannelID       string          `json:"channel_id,omitempty"`
	Channel         string          `json:"channel,omitempty"`
	Availability    string          `json:"availability"`
	AgeLimit        int             `json:"age_limit,omitempty"`
	OwnerID         int64           `json:"owner_id"`
	CapturedAt      time.Time       `json:"captured_at"`
	PublishingSince time.Time       `json:"publishing_since,omitzero"`
	Recording       bool            `json:"recording,omitempty"`
	Metadata        domain.Metadata `json:"metadata"`
	Files           []entry         `json:"files"`
}

// entry is one file of an item.
type entry struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func describe(item domain.KeptItem, files []entry) manifest {
	return manifest{
		Version: manifestVersion, Identifier: item.Identifier, Title: item.Title, URL: item.URL, Site: item.Site,
		VideoID: item.VideoID, Extractor: item.Extractor, ChannelID: item.ChannelID, Channel: item.Channel,
		Availability: item.Availability, AgeLimit: item.AgeLimit, OwnerID: item.OwnerID, CapturedAt: item.CapturedAt,
		PublishingSince: item.PublishingSince, Metadata: item.Metadata, Files: files,
	}
}

// item returns what the manifest describes, with the paths of the files.
func (m manifest) item(dir string) domain.KeptItem {
	item := domain.KeptItem{
		Item:  domain.Item{Identifier: m.Identifier, Metadata: m.Metadata},
		Title: m.Title, URL: m.URL, Site: m.Site, VideoID: m.VideoID, Extractor: m.Extractor,
		ChannelID: m.ChannelID, Channel: m.Channel, Availability: m.Availability, AgeLimit: m.AgeLimit,
		OwnerID: m.OwnerID, CapturedAt: m.CapturedAt, PublishingSince: m.PublishingSince,
	}
	for _, file := range m.Files {
		item.Files = append(item.Files, domain.File{
			Name: file.Name, Size: file.Size, Path: filepath.Join(dir, m.Identifier, filesDir, filepath.FromSlash(file.Name)),
		})
	}
	return item
}

func (m manifest) find(name string) (entry, bool) {
	for _, file := range m.Files {
		if file.Name == name {
			return file, true
		}
	}
	return entry{}, false
}

// load reads and checks the manifest of an item.
func (s *Store) load(root *os.Root, identifier string) (manifest, error) {
	if !identifierPattern.MatchString(identifier) {
		return manifest{}, domain.ErrKeptItemNotFound
	}
	file, err := root.Open(path.Join(identifier, manifestName))
	if errors.Is(err, fs.ErrNotExist) {
		return manifest{}, domain.ErrKeptItemNotFound
	}
	if err != nil {
		return manifest{}, fmt.Errorf("open kept item %s: %w", identifier, err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, maxManifest))
	if err != nil {
		return manifest{}, fmt.Errorf("read kept item %s: %w", identifier, err)
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return manifest{}, fmt.Errorf("kept item %s is damaged: %w", identifier, err)
	}
	if m.Version != manifestVersion || m.Identifier != identifier {
		return manifest{}, fmt.Errorf("kept item %s: its description is of another item or version", identifier)
	}
	for _, file := range m.Files {
		if !validName(file.Name) {
			return manifest{}, fmt.Errorf("kept item %s: a file name leaves the item", identifier)
		}
	}
	return m, nil
}

// save replaces the manifest in dir, which is relative to root, in one step.
func (m manifest) save(root *os.Root, dir string) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("describe kept item: %w", err)
	}
	draft := path.Join(dir, manifestName+".new")
	file, err := root.OpenFile(draft, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("describe kept item: %w", err)
	}
	_, writeErr := file.Write(append(raw, '\n'))
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		_ = root.Remove(draft)
		return fmt.Errorf("describe kept item: %w", err)
	}
	if err := root.Rename(draft, path.Join(dir, manifestName)); err != nil {
		return fmt.Errorf("describe kept item: %w", err)
	}
	return nil
}

// validName accepts the names that files have in an item: relative, with forward
// slashes for the pages of a chat.
func validName(name string) bool {
	return name != "" && name == path.Clean(name) && filepath.IsLocal(filepath.FromSlash(name))
}
