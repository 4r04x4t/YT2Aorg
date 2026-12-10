package ytdlp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// maxNesting is how many levels of playlists inside playlists Entries
// follows (channel → playlists tab → playlist is two).
const maxNesting = 3

// commonArgs start every call: the user's yt-dlp config is ignored so that
// it cannot add transcoding or other options behind YT2Aorg's back.
func commonArgs() []string {
	return []string{"--ignore-config", "--no-colors"}
}

// finishArgs appends the per-call session options, the configured extra
// arguments, "--" and the URL.
func (r *Runner) finishArgs(args []string, url string, opts domain.FetchOptions) []string {
	if opts.CookiesFile != "" {
		args = append(args, "--cookies", opts.CookiesFile)
	}
	if opts.Proxy != "" {
		args = append(args, "--proxy", opts.Proxy)
	}
	args = append(args, r.opts.ExtraArgs...)
	return append(args, "--", url)
}

// Entries lists the videos behind url without downloading them, using
// yt-dlp's flat playlist mode. Playlists nested inline (channel tabs) and
// playlists referenced by URL (a channel's Playlists tab) are followed up to
// maxNesting levels; each video is listed once. A single video yields one
// entry.
func (r *Runner) Entries(ctx context.Context, url string, opts domain.FetchOptions) ([]ports.Entry, error) {
	c := &collector{r: r, opts: opts, seen: map[string]bool{}, visited: map[string]bool{}}
	if err := c.resolve(ctx, url, 0); err != nil {
		return nil, err
	}
	return c.out, nil
}

// Probe returns the full metadata of one video without downloading it.
func (r *Runner) Probe(ctx context.Context, url string, opts domain.FetchOptions) (domain.Info, error) {
	args := append(commonArgs(), "-J", "--no-playlist", "--no-warnings")
	out, err := r.run(ctx, runCall{args: r.finishArgs(args, url, opts), redactor: newRedactor(opts)})
	if err != nil {
		return domain.Info{}, err
	}
	info, err := domain.ParseInfo(out)
	if err != nil {
		return domain.Info{}, err
	}
	if info.Type == "playlist" || info.Type == "multi_video" {
		return domain.Info{}, fmt.Errorf("%w: %s is a %s, not a single video", domain.ErrUnsupportedURL, url, info.Type)
	}
	return info, nil
}

// flatEntry is the part of a yt-dlp (flat) listing that Entries reads.
type flatEntry struct {
	Type        string       `json:"_type"`
	ID          string       `json:"id"`
	IEKey       string       `json:"ie_key"`
	Extractor   string       `json:"extractor"`
	URL         string       `json:"url"`
	WebpageURL  string       `json:"webpage_url"`
	OriginalURL string       `json:"original_url"`
	Title       string       `json:"title"`
	Entries     []*flatEntry `json:"entries"`
}

// collector walks listings and gathers unique video entries.
type collector struct {
	r       *Runner
	opts    domain.FetchOptions
	seen    map[string]bool // extractor + id of listed videos
	visited map[string]bool // playlist URLs already listed
	out     []ports.Entry
}

func (c *collector) resolve(ctx context.Context, url string, depth int) error {
	if c.visited[url] {
		return nil
	}
	if depth > maxNesting {
		return fmt.Errorf("%w: playlists nested more than %d levels deep at %s", domain.ErrUnsupportedURL, maxNesting, url)
	}
	c.visited[url] = true
	args := append(commonArgs(), "--flat-playlist", "-J", "--no-warnings")
	out, err := c.r.run(ctx, runCall{args: c.r.finishArgs(args, url, c.opts), redactor: newRedactor(c.opts)})
	if err != nil {
		return err
	}
	var root flatEntry
	if err := json.Unmarshal(out, &root); err != nil {
		return fmt.Errorf("%w: yt-dlp listing of %s: %v", domain.ErrInvalidInfo, url, err)
	}
	return c.walk(ctx, &root, depth)
}

func (c *collector) walk(ctx context.Context, e *flatEntry, depth int) error {
	switch {
	case e.Entries != nil:
		for _, child := range e.Entries {
			if child == nil {
				continue
			}
			if err := c.walk(ctx, child, depth); err != nil {
				return err
			}
		}
	case e.isPlaylistRef():
		return c.resolve(ctx, e.URL, depth+1)
	default:
		c.add(e)
	}
	return nil
}

// isPlaylistRef reports whether e points at another listing by URL.
func (e *flatEntry) isPlaylistRef() bool {
	if e.URL == "" {
		return false
	}
	if e.Type == "playlist" {
		return true
	}
	if e.Type != "url" && e.Type != "url_transparent" {
		return false
	}
	key := strings.ToLower(e.IEKey)
	return strings.HasSuffix(key, "tab") || strings.Contains(key, "playlist") ||
		strings.Contains(e.URL, "/playlist?list=")
}

func (c *collector) add(e *flatEntry) {
	entry := ports.Entry{ID: e.ID, Extractor: e.Extractor, URL: firstNonEmpty(e.WebpageURL, e.URL, e.OriginalURL), Title: e.Title}
	if entry.Extractor == "" {
		// Flat entries carry only the extractor key ("Youtube"); its lowercase
		// form equals the extractor name for the common sites.
		entry.Extractor = strings.ToLower(e.IEKey)
	}
	if entry.ID == "" || entry.URL == "" {
		return
	}
	key := entry.Extractor + "\x00" + entry.ID
	if c.seen[key] {
		return
	}
	c.seen[key] = true
	c.out = append(c.out, entry)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
