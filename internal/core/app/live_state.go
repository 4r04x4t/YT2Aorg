package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// liveStateFile holds a liveState. No recorder file starts with a dot.
	liveStateFile = ".yt2aorg-live.json"
	// liveHeldDir holds segments that cannot be published yet.
	liveHeldDir = "held"
	// liveScrap is the size up to which an undelivered file is no footage: a
	// segment that was opened just before the recorder stopped.
	liveScrap = 64 << 10
)

// liveState is what a live job must still know after a restart and what the
// segment ledger does not hold. It lives in the job's work directory.
type liveState struct {
	VideoID     string          `json:"video_id"`
	Extractor   string          `json:"extractor"`
	Title       string          `json:"title"`
	URL         string          `json:"url"`
	StreamStart int64           `json:"stream_start,omitempty"`
	Identifier  string          `json:"identifier"`
	Metadata    domain.Metadata `json:"metadata"`
	// PublicAt is when the site last said that the stream is public, and
	// RefusedAt when it first refused it after that. See live_access.go for
	// the rules.
	PublicAt  time.Time `json:"public_at,omitzero"`
	RefusedAt time.Time `json:"refused_at,omitzero"`
	// Closed is set when the stream went on without the public.
	Closed bool `json:"closed,omitempty"`
	// PublicThrough is the last segment that may be published, JudgedThrough
	// the last one for which the site was asked.
	PublicThrough int `json:"public_through,omitempty"`
	JudgedThrough int `json:"judged_through,omitempty"`
	// Creating is set before the first upload that creates the item.
	Creating bool `json:"creating,omitempty"`
	// Owned is set when archive.org accepted that upload, or the first one
	// into an incomplete item the user asked to fill.
	Owned bool `json:"owned,omitempty"`
	// Accepted holds the files that archive.org accepted but does not list
	// yet, by the name of the first one of each upload.
	Accepted map[string]time.Time `json:"accepted,omitempty"`
	Coverage liveCoverage         `json:"coverage"`
	// Ended is set once the whole stream is recorded. Every segment is in the
	// ledger then, and the stream must never be recorded again.
	Ended bool `json:"ended,omitempty"`
	// Files are the side files to publish after the segments. Rendered is set
	// when they include the generated chat pages, which must not be generated
	// twice: another avatar would make them differ from the archived ones.
	Files    []liveFile `json:"files,omitempty"`
	Rendered bool       `json:"rendered,omitempty"`
}

// liveFile is a side file; Path is relative to the work directory.
type liveFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// liveCoverage is what the recorder has proved about the recording.
type liveCoverage struct {
	Known           bool      `json:"known,omitempty"`
	FromStart       bool      `json:"from_start,omitempty"`
	FirstCapturedAt time.Time `json:"first_captured_at,omitzero"`
}

// add merges what is proved about a segment or a whole run. first tells that
// it belongs to the first run of the job. A later run cannot tell what an
// earlier one missed, so it only counts when it holds the stream's beginning.
func (c *liveCoverage) add(first, known, fromStart bool, capturedAt time.Time) {
	fromStart = known && fromStart
	if known && (first || fromStart) {
		c.Known = true
		c.FromStart = c.FromStart || fromStart
	}
	switch {
	case capturedAt.IsZero():
	case c.FirstCapturedAt.IsZero() && (first || fromStart),
		!c.FirstCapturedAt.IsZero() && capturedAt.Before(c.FirstCapturedAt):
		c.FirstCapturedAt = capturedAt.UTC()
	}
}

// describe returns metadata with the proved coverage added. What is not
// proved is left out rather than guessed.
func (c liveCoverage) describe(metadata domain.Metadata) domain.Metadata {
	described := make(domain.Metadata, len(metadata)+2)
	for key, values := range metadata {
		described[key] = append([]string(nil), values...)
	}
	if c.Known {
		described.Set("live_from_start", strconv.FormatBool(c.FromStart))
	}
	if !c.FirstCapturedAt.IsZero() {
		described.Set("first_captured_at", c.FirstCapturedAt.UTC().Format(time.RFC3339))
	}
	return described
}

// loadState reads what an earlier run of this job left behind.
func (r *liveRun) loadState() error {
	path := filepath.Join(r.dir, liveStateFile)
	raw, err := os.ReadFile(path) // #nosec G304 -- fixed name in the private work directory
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read live state: %w", err)
	}
	var state liveState
	err = json.Unmarshal(raw, &state)
	if err == nil && (state.VideoID == "" || state.Identifier == "") {
		err = errors.New("it does not name the stream")
	}
	if err != nil {
		// Starting over could record a finished stream a second time.
		return fmt.Errorf("live state %s is damaged; inspect it before retrying: %w", path, err)
	}
	r.state = state
	r.info = domain.Info{
		ID: state.VideoID, Extractor: state.Extractor, Title: state.Title,
		WebpageURL: state.URL, ReleaseTimestamp: state.StreamStart,
	}
	r.metadata = state.Metadata
	r.result.Identifier, r.result.Title = state.Identifier, state.Title
	r.owned = state.Owned
	return nil
}

// saveState replaces the state file atomically.
func (r *liveRun) saveState() error {
	raw, err := json.Marshal(r.state)
	if err != nil {
		return fmt.Errorf("encode live state: %w", err)
	}
	file, err := os.CreateTemp(r.dir, liveStateFile+"-*") // mode 0600
	if err != nil {
		return fmt.Errorf("save live state: %w", err)
	}
	_, writeErr := file.Write(raw)
	err = errors.Join(writeErr, file.Sync(), file.Close())
	if err == nil {
		err = os.Rename(file.Name(), filepath.Join(r.dir, liveStateFile))
	}
	if err != nil {
		_ = os.Remove(file.Name())
		return fmt.Errorf("save live state: %w", err)
	}
	return nil
}

// describe adopts the metadata of a stream that is open to the public.
func (r *liveRun) describe(info domain.Info) {
	r.info = info
	r.metadata = r.Items.Metadata(info, r.options.Collection, r.options.Meta)
	r.result.Identifier, r.result.Title = r.Items.Identifier(info), info.Title
	r.state.VideoID, r.state.Extractor, r.state.Title = info.ID, info.Extractor, info.Title
	r.state.StreamStart = info.ReleaseTimestamp
	r.state.Identifier, r.state.Metadata = r.result.Identifier, r.metadata
	r.state.URL = r.url
	// A link such as /@channel/live leads to another stream later, so the
	// video's own page is used from here on.
	if info.WebpageURL != "" && siteKey(info.WebpageURL) == siteKey(r.url) {
		r.state.URL = info.WebpageURL
	}
}

// address is the page of the stream.
func (r *liveRun) address() string {
	return first(r.state.URL, r.url)
}

// keepFiles remembers the side files the recorder returned.
func (r *liveRun) keepFiles(files []domain.File) error {
	r.state.Files, r.state.Rendered = nil, false
	for _, file := range files {
		path, err := r.privatePath(file.Path)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(r.absoluteDir(), path)
		if err != nil {
			return fmt.Errorf("locate %s: %w", file.Name, err)
		}
		r.state.Files = append(r.state.Files, liveFile{Name: file.Name, Path: filepath.ToSlash(relative)})
	}
	return nil
}

// cleaned reports that the work directory of an earlier run is gone.
func (r *liveRun) cleaned() bool {
	_, err := os.Stat(r.dir)
	return errors.Is(err, os.ErrNotExist)
}

// clean removes the work directory after everything in it is archived. It
// refuses when footage is left that the ledger does not list as uploaded, also
// under a name with a suffix, which the recorder gives to files it rejects.
func (r *liveRun) clean(ctx context.Context) error {
	entries, err := os.ReadDir(r.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("clean live work directory: %w", err)
	}
	segments, err := r.Segments.ListLiveSegments(ctx, r.Job.ID)
	if err != nil {
		return fmt.Errorf("clean live work directory: %w", err)
	}
	uploaded := make(map[string]bool, len(segments))
	for _, segment := range segments {
		uploaded[segment.Name] = !segment.UploadedAt.IsZero()
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("clean live work directory: %w", err)
		}
		stem, _, media := strings.Cut(entry.Name(), ".mkv")
		if media && info.Mode().IsRegular() && info.Size() > liveScrap && !uploaded[stem+".mkv"] {
			return fmt.Errorf("%s was not delivered by the recorder; %s is kept for inspection", entry.Name(), r.dir)
		}
	}
	if err := os.RemoveAll(r.dir); err != nil {
		return fmt.Errorf("clean live work directory: %w", err)
	}
	return nil
}

// absoluteDir is the work directory as an absolute path.
func (r *liveRun) absoluteDir() string {
	dir, err := filepath.Abs(r.dir)
	if err != nil {
		return r.dir
	}
	return dir
}

// privatePath returns path as an absolute path inside the work directory.
func (r *liveRun) privatePath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve live file: %w", err)
	}
	relative, err := filepath.Rel(r.absoluteDir(), absolute)
	if err != nil || !filepath.IsLocal(relative) {
		return "", fmt.Errorf("live file %s is outside its private work directory", path)
	}
	return absolute, nil
}
