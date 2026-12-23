package ytdlp

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// emptyAnnotations is the annotations file YouTube serves for videos without
// annotations; tubeup deletes it before upload (tubeup/utils.py).
const emptyAnnotations = `<?xml version="1.0" encoding="UTF-8" ?><document><annotations></annotations></document>`

const infoJSONSuffix = ".info.json"

// partialFile matches the end of the names of files yt-dlp leaves behind when
// a download stops: .part, .part-Frag3, .ytdl, .temp.mp4.
var partialFile = regexp.MustCompile(`\.(part|ytdl|temp)($|[.-])`)

// collect checks the finished download and lists its files.
func (t *transfer) collect() (ports.Download, error) {
	names, err := regularFiles(t.dir)
	if err != nil {
		return ports.Download{}, err
	}
	base, err := videoBase(names)
	if err != nil {
		return ports.Download{}, err
	}
	data, err := os.ReadFile(filepath.Join(t.dir, base+infoJSONSuffix)) //nolint:gosec // G304: file yt-dlp just wrote into our directory
	if err != nil {
		return ports.Download{}, fmt.Errorf("read info.json: %w", err)
	}
	info, err := domain.ParseInfo(data)
	if err != nil {
		return ports.Download{}, err
	}
	var own []string
	for _, name := range names {
		if strings.HasPrefix(name, base+".") {
			own = append(own, name)
		}
	}
	if err := t.checkMedia(); err != nil {
		return ports.Download{}, err
	}
	if err := t.checkLeftovers(own, base); err != nil {
		return ports.Download{}, err
	}
	if err := removeEmptySideFiles(t.dir, base, info); err != nil {
		return ports.Download{}, err
	}
	files, err := listFiles(t.dir, own)
	if err != nil {
		return ports.Download{}, err
	}
	return ports.Download{Info: info, Files: files}, nil
}

// checkMedia fails unless every media file that yt-dlp selected is there and
// together they stay within the limit.
func (t *transfer) checkMedia() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.media) == 0 {
		return fmt.Errorf("%w: yt-dlp selected no video or audio file", domain.ErrIncompleteDownload)
	}
	var missing []string
	var total int64
	for _, m := range t.media {
		st, err := os.Stat(filepath.Join(t.dir, m.name))
		if !m.finished || err != nil || st.Size() == 0 {
			missing = append(missing, m.name)
			continue
		}
		total += st.Size()
	}
	switch {
	case t.limit > 0 && total > t.limit, t.skipped && len(missing) > 0:
		return t.limitError()
	case len(missing) > 0:
		return fmt.Errorf("%w: yt-dlp did not finish %s", domain.ErrIncompleteDownload, strings.Join(missing, ", "))
	}
	return nil
}

// checkLeftovers fails when names, which all start with base, include an
// unfinished media file or a stream that was not joined. An unfinished
// subtitle is deleted instead: the video is worth archiving without it.
func (t *transfer) checkLeftovers(names []string, base string) error {
	var leftovers []string
	for _, name := range names {
		// The ID may contain ".part." itself, so only the rest counts.
		rest := strings.TrimPrefix(name, base)
		partial := partialFile.FindStringIndex(rest)
		switch {
		case t.isStream(name):
			leftovers = append(leftovers, name)
		case partial == nil:
		case isSubtitle(rest[:partial[0]]):
			if err := os.Remove(filepath.Join(t.dir, name)); err != nil {
				return fmt.Errorf("remove unfinished subtitle: %w", err)
			}
			t.warn("left out an unfinished subtitle file: " + name)
		default:
			leftovers = append(leftovers, name)
		}
	}
	if len(leftovers) > 0 {
		return fmt.Errorf("%w: partial files remain: %s", domain.ErrIncompleteDownload, strings.Join(leftovers, ", "))
	}
	return nil
}

// isStream reports whether name is a separate stream that yt-dlp should have
// joined and deleted.
func (t *transfer) isStream(name string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.ContainsFunc(t.media, func(m mediaFile) bool { return slices.Contains(m.streams, name) })
}

// isSubtitle reports whether a file name has a subtitle extension.
func isSubtitle(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".vtt", ".srt", ".ass", ".ssa", ".ttml", ".dfxp", ".tt", ".srv1", ".srv2", ".srv3",
		".json3", ".json", ".xml", ".lrc", ".sbv", ".scc", ".sami", ".smi":
		return true
	}
	return false
}

// regularFiles returns the names of the non-hidden regular files in dir.
func regularFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read download directory: %w", err)
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// videoBase returns the common name prefix of the video's files, taken from
// its info.json.
func videoBase(names []string) (string, error) {
	var bases []string
	for _, name := range names {
		if base, ok := strings.CutSuffix(name, infoJSONSuffix); ok {
			bases = append(bases, base)
		}
	}
	switch len(bases) {
	case 0:
		return "", fmt.Errorf("%w: yt-dlp wrote no info.json", domain.ErrIncompleteDownload)
	case 1:
		return bases[0], nil
	default:
		return "", fmt.Errorf("download directory holds more than one video: %s", strings.Join(bases, ", "))
	}
}

// removeEmptySideFiles deletes an empty description and an empty annotations
// file, as tubeup does before upload.
func removeEmptySideFiles(dir, base string, info domain.Info) error {
	desc := filepath.Join(dir, base+".description")
	emptyInInfo := info.Description != nil && *info.Description == ""
	if err := removeIf(desc, func(content []byte) bool {
		return emptyInInfo || len(content) == 0
	}); err != nil {
		return err
	}
	return removeIf(filepath.Join(dir, base+".annotations.xml"), func(content []byte) bool {
		trimmed := bytes.TrimSpace(content)
		return len(trimmed) == 0 || string(trimmed) == emptyAnnotations
	})
}

// removeIf deletes path when it exists and empty reports true for its content.
func removeIf(path string, empty func([]byte) bool) error {
	content, err := os.ReadFile(path) //nolint:gosec // G304: side file in our download directory
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read side file: %w", err)
	}
	if !empty(content) {
		return nil
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove empty side file: %w", err)
	}
	return nil
}

// listFiles returns the files among names that still exist, sorted by name.
func listFiles(dir string, names []string) ([]domain.File, error) {
	sort.Strings(names)
	files := make([]domain.File, 0, len(names))
	for _, name := range names {
		path := filepath.Join(dir, name)
		st, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("stat downloaded file: %w", err)
		}
		files = append(files, domain.File{Name: name, Path: path, Size: st.Size()})
	}
	return files, nil
}
