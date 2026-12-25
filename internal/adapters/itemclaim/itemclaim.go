// Package itemclaim lets the programs that use one data directory take turns with an
// item on archive.org. archive.org needs minutes or hours to list a new item, so a
// second program that looks there sees nothing and would send the whole video again.
//
// Every item that is worked on has a file, which its user keeps locked. The system
// releases the lock when the program ends, however it ends. What was sent to an item
// that archive.org does not list yet stays noted in the file.
package itemclaim

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/filelock"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	suffix = ".item"
	// oldAge is the age from which a note says nothing any more: archive.org lists an
	// item within a day.
	oldAge = 48 * time.Hour
)

var _ ports.ItemClaims = Dir{}

// Dir implements ports.ItemClaims with files in one directory.
type Dir struct{ Path string }

// note is the content of a file.
type note struct {
	// Holder is the job that uses the item, "" for a command.
	Holder string          `json:"holder"`
	Sent   domain.SentItem `json:"sent"`
}

// safeName matches the identifiers that archive.org accepts.
var safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Claim implements ports.ItemClaims. A disk without locks protects nothing, so everybody
// gets the item there.
func (d Dir) Claim(identifier, holder string) (ports.ItemClaim, string, error) {
	if !safeName.MatchString(identifier) {
		return nil, "", fmt.Errorf("claim item: bad identifier %q", identifier)
	}
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		return nil, "", fmt.Errorf("claim item: %w", err)
	}
	d.removeOld()
	path := filepath.Join(d.Path, identifier+suffix)
	for {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- a checked name in our own directory
		if err != nil {
			return nil, "", fmt.Errorf("claim item: %w", err)
		}
		locked, err := filelock.TryLock(file)
		switch {
		case errors.Is(err, filelock.ErrUnsupported):
			_ = file.Close()
			return free{}, "", nil
		case err != nil:
			return nil, "", errors.Join(fmt.Errorf("claim item: %w", err), file.Close())
		case !locked:
			_ = file.Close()
			return nil, read(path).Holder, nil
		case !inPlace(file, path):
			_ = file.Close() // its last user has just deleted it
			continue
		}
		c := &claim{file: file, path: path, note: read(path)}
		c.note.Holder = holder
		return c, "", c.write()
	}
}

func inPlace(file *os.File, path string) bool {
	mine, err := file.Stat()
	if err != nil {
		return false
	}
	there, err := os.Stat(path)
	return err == nil && os.SameFile(mine, there)
}

// read returns what a file says; a damaged one says nothing.
func read(path string) note {
	var n note
	raw, err := os.ReadFile(path) // #nosec G304 -- a checked name in our own directory
	if err != nil || json.Unmarshal(raw, &n) != nil {
		return note{}
	}
	return n
}

// removeOld deletes the notes that nobody asks for any more.
func (d Dir) removeOld() {
	entries, err := os.ReadDir(d.Path)
	if err != nil {
		return
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !strings.HasSuffix(entry.Name(), suffix) || time.Since(info.ModTime()) < oldAge {
			continue
		}
		path := filepath.Join(d.Path, entry.Name())
		file, err := os.OpenFile(path, os.O_RDWR, 0) // #nosec G304 -- a file of our own directory
		if err != nil {
			continue
		}
		locked, err := filelock.TryLock(file)
		if err == nil && locked {
			remove(file, path)
			continue
		}
		_ = file.Close()
	}
}

// remove deletes a locked file. Windows deletes no open file, so there it is closed
// first.
func remove(file *os.File, path string) {
	if os.Remove(path) != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return
	}
	_ = file.Close()
}

type claim struct {
	file *os.File
	path string
	note note
}

func (c *claim) write() error {
	raw, err := json.Marshal(c.note)
	if err != nil {
		return fmt.Errorf("note item: %w", err)
	}
	if _, err := c.file.WriteAt(raw, 0); err != nil {
		return fmt.Errorf("note item: %w", err)
	}
	if err := errors.Join(c.file.Truncate(int64(len(raw))), c.file.Sync()); err != nil {
		return fmt.Errorf("note item: %w", err)
	}
	return nil
}

// Sent implements ports.ItemClaim.
func (c *claim) Sent() domain.SentItem { return c.note.Sent }

// SetSent implements ports.ItemClaim.
func (c *claim) SetSent(sent domain.SentItem) error {
	c.note.Sent = sent
	return c.write()
}

// Release implements ports.ItemClaim.
func (c *claim) Release() {
	if c.note.Sent.At.IsZero() {
		remove(c.file, c.path)
		return
	}
	_ = c.file.Close()
}

// free is a claim on a disk without locks.
type free struct{}

func (free) Sent() domain.SentItem         { return domain.SentItem{} }
func (free) SetSent(domain.SentItem) error { return nil }
func (free) Release()                      {}
