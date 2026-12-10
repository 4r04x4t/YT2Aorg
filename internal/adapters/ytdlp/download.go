package ytdlp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// emptyAnnotations is the annotations file YouTube serves for videos without
// annotations; tubeup deletes it before upload (tubeup/utils.py).
const emptyAnnotations = `<?xml version="1.0" encoding="UTF-8" ?><document><annotations></annotations></document>`

const infoJSONSuffix = ".info.json"

var (
	// partialFile matches files yt-dlp leaves behind when a download stops:
	// x.part, x.part-Frag3, x.ytdl, x.temp.mp4.
	partialFile = regexp.MustCompile(`\.(part|ytdl|temp)($|[.-])`)
	// formatFile matches a single-format file such as x.f137.mp4 or
	// x.f251-drc.webm; in mux mode it is a leftover of an unfinished merge.
	formatFile = regexp.MustCompile(`\.f[0-9][^.]*\.`)
)

// Download downloads one video into dir at original quality, without any
// transcoding (D28), together with its info.json, description, thumbnail and
// subtitles, like tubeup does. dir must hold files of this one video only; it
// is created when missing. A relative dir is taken relative to the current
// working directory, and the returned file paths are absolute.
//
// In mux mode (default) the best video and best audio are joined losslessly
// into a container yt-dlp picks for their codecs. In separate mode they are
// kept as delivered, named <id>.f<format>.<ext>.
//
// The download fails with domain.ErrIncompleteDownload when partial files
// remain. Empty .description and .annotations.xml files are deleted.
func (r *Runner) Download(ctx context.Context, url, dir string, opts domain.FetchOptions) (ports.Download, error) {
	// yt-dlp runs in dir and resolves -P against its own working directory,
	// so a relative dir would be applied twice (dir/dir).
	dir, err := filepath.Abs(dir)
	if err != nil {
		return ports.Download{}, fmt.Errorf("resolve download directory: %w", err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return ports.Download{}, fmt.Errorf("create download directory: %w", err)
	}
	call := runCall{dir: dir, args: downloadArgs(dir, opts), onLine: r.progressLine}
	if _, err := r.runSession(ctx, call, url, opts); err != nil {
		return ports.Download{}, err
	}
	return collect(dir, opts.Mode())
}

// downloadArgs returns the arguments of a download into dir, without the
// session options and the URL that runSession appends.
func downloadArgs(dir string, opts domain.FetchOptions) []string {
	args := commonArgs()
	if opts.Mode() == domain.StreamsSeparate {
		args = append(args, "-f", "bv*,ba", "-P", dir,
			"-o", "%(id)s.f%(format_id)s.%(ext)s",
			// Side files are written once per video, not once per format.
			"-o", "infojson:%(id)s.%(ext)s",
			"-o", "description:%(id)s.%(ext)s",
			"-o", "thumbnail:%(id)s.%(ext)s",
			"-o", "subtitle:%(id)s.%(ext)s")
	} else {
		args = append(args, "-f", "bv*+ba/b", "-P", dir, "-o", "%(id)s.%(ext)s")
	}
	args = append(args,
		"--write-info-json", "--write-description", "--write-thumbnail",
		"--write-subs", "--sub-langs", "all,-live_chat",
		"--restrict-filenames", "--no-overwrites", "--continue",
		"--retries", "20", "--fragment-retries", "20",
		"--no-playlist", "--newline", "--progress-template", "download:"+progressTemplate)
	if opts.MaxFilesize > 0 {
		args = append(args, "--max-filesize", strconv.FormatInt(opts.MaxFilesize, 10))
	}
	return args
}

func (r *Runner) progressLine(line string) {
	if r.opts.OnProgress == nil {
		return
	}
	if p, ok := parseProgress(line); ok {
		r.opts.OnProgress(p)
	}
}

// collect checks the finished download in dir and lists its files.
func collect(dir string, mode domain.StreamMode) (ports.Download, error) {
	names, err := regularFiles(dir)
	if err != nil {
		return ports.Download{}, err
	}
	base, err := videoBase(names)
	if err != nil {
		return ports.Download{}, err
	}
	data, err := os.ReadFile(filepath.Join(dir, base+infoJSONSuffix)) //nolint:gosec // G304: file yt-dlp just wrote into our directory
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
	if leftovers := partials(own, mode); len(leftovers) > 0 {
		return ports.Download{}, fmt.Errorf("%w: partial files remain: %s", domain.ErrIncompleteDownload, strings.Join(leftovers, ", "))
	}
	if err := removeEmptySideFiles(dir, base, info); err != nil {
		return ports.Download{}, err
	}
	files, err := listFiles(dir, own)
	if err != nil {
		return ports.Download{}, err
	}
	if !hasMedia(files) {
		return ports.Download{}, fmt.Errorf("%w: no video or audio file was written (larger than the size limit, or skipped by yt-dlp)", domain.ErrIncompleteDownload)
	}
	return ports.Download{Info: info, Files: files}, nil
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

func partials(names []string, mode domain.StreamMode) []string {
	var out []string
	for _, name := range names {
		if partialFile.MatchString(name) || (mode == domain.StreamsMux && formatFile.MatchString(name)) {
			out = append(out, name)
		}
	}
	return out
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

// sideFileSuffixes are the files written next to the media.
var sideFileSuffixes = []string{
	".info.json", ".description", ".annotations.xml", ".jpg", ".jpeg", ".png", ".webp",
	".vtt", ".srt", ".ass", ".ttml", ".srv1", ".srv2", ".srv3", ".json3", ".lrc",
}

// hasMedia reports whether files include something other than side files.
func hasMedia(files []domain.File) bool {
	for _, f := range files {
		side := false
		for _, suf := range sideFileSuffixes {
			if strings.HasSuffix(strings.ToLower(f.Name), suf) {
				side = true
				break
			}
		}
		if !side {
			return true
		}
	}
	return false
}
