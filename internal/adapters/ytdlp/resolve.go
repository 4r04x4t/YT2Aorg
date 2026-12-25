package ytdlp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// maxNesting is how many levels of playlists inside playlists Entries
// follows (channel → playlists tab → playlist is two).
const maxNesting = 3

// commonArgs start every call: the user's yt-dlp config is ignored so that
// it cannot add transcoding or other options behind YT2Aorg's back, and the
// output is UTF-8 on every system, because Classify reads it.
func commonArgs() []string {
	return []string{"--ignore-config", "--no-colors", "--encoding", "utf-8"}
}

// Entries lists the videos behind url without downloading them, using
// yt-dlp's flat playlist mode. Playlists nested inline (channel tabs) and
// playlists referenced by URL (a channel's Playlists tab) are followed up to
// maxNesting levels; each video is listed once. A single video yields one
// entry, with its metadata. A video the site lists without an ID gets one derived
// from its URL; Probe tells the real one.
//
// A channel section that does not exist fails with domain.ErrSectionMissing,
// which callers treat as an empty section.
func (r *Runner) Entries(ctx context.Context, url string, opts domain.FetchOptions) ([]ports.Entry, error) {
	return r.EntriesUpTo(ctx, url, opts, 0)
}

// EntriesUpTo is Entries for the first n videos of each listing; 0 means all.
func (r *Runner) EntriesUpTo(ctx context.Context, url string, opts domain.FetchOptions, n int) ([]ports.Entry, error) {
	c := &collector{r: r, opts: opts, limit: n, seen: map[string]bool{}, visited: map[string]bool{}}
	if err := c.resolve(ctx, url, 0); err != nil {
		return nil, err
	}
	if c.unusable > 0 {
		text := fmt.Sprintf("listed videos without a link, which cannot be archived: %d", c.unusable)
		if len(c.out) == 0 {
			return nil, fmt.Errorf("%w: %s", domain.ErrInvalidInfo, text)
		}
		if r.opts.OnWarning != nil {
			r.opts.OnWarning(text)
		}
	}
	return c.out, nil
}

// Probe returns the full metadata of one video without downloading it. For a
// stream that is scheduled but has not begun, LiveStatus is "is_upcoming" and
// ReleaseTimestamp tells the start when the site does.
func (r *Runner) Probe(ctx context.Context, url string, opts domain.FetchOptions) (domain.Info, error) {
	out, err := r.extract(ctx, url, opts, "-J", "--no-playlist", "--no-warnings")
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

// notStarted matches the messages with which yt-dlp's extractors refuse a
// scheduled stream, e.g. "This live event will begin in 3 days", "Premieres in
// 10 hours" or "This livestream has not yet started".
var notStarted = regexp.MustCompile(`(?i)\b(?:event|premiere|stream|livestream|broadcast|space) (?:will (?:begin|start)|(?:has )?not (?:yet )?started)|\bpremieres in\b`)

// extract runs yt-dlp with args and returns the JSON document it prints.
//
// yt-dlp fails for a stream that has not begun, because it has no formats
// yet. --ignore-no-formats-error returns its metadata, but it also turns bot
// checks, private and members-only videos into apparent successes. So the
// option is used only after yt-dlp has said that the stream has not begun, and
// its answer counts only when it says the same.
func (r *Runner) extract(ctx context.Context, url string, opts domain.FetchOptions, args ...string) ([]byte, error) {
	args = append(commonArgs(), args...)
	out, err := r.runSession(ctx, runCall{args: args}, url, opts)
	if !refusedUpcoming(err) {
		return out, err
	}
	out, againErr := r.runSession(ctx, runCall{args: append(args, "--ignore-no-formats-error")}, url, opts)
	if againErr != nil {
		return nil, againErr
	}
	var status struct {
		LiveStatus string `json:"live_status"`
	}
	if json.Unmarshal(out, &status) != nil || status.LiveStatus != "is_upcoming" {
		return nil, err
	}
	return out, nil
}

// refusedUpcoming reports whether yt-dlp refused a video only because it is a
// stream that has not begun.
func refusedUpcoming(err error) bool {
	var ytErr *Error
	return errors.As(err, &ytErr) && (ytErr.Kind == nil || errors.Is(ytErr.Kind, domain.ErrUnavailable)) &&
		notStarted.MatchString(ytErr.Message)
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
	Thumbnail   string       `json:"thumbnail"`
	Duration    listedLength `json:"duration"`
	Entries     []*flatEntry `json:"entries"`
}

// listedLength is a length in seconds. What is no number counts as unknown, because
// a listing is worth more than the length of one of its videos.
type listedLength time.Duration

// UnmarshalJSON implements json.Unmarshaler.
func (l *listedLength) UnmarshalJSON(raw []byte) error {
	var seconds float64
	if json.Unmarshal(raw, &seconds) == nil && seconds > 0 && seconds < longestListed.Seconds() {
		*l = listedLength(seconds * float64(time.Second))
	}
	return nil
}

// longestListed is longer than any video. A longer one is a mistake of the site.
const longestListed = 10000 * time.Hour

// collector walks listings and gathers unique video entries.
type collector struct {
	r       *Runner
	opts    domain.FetchOptions
	limit   int             // entries per listing; 0 means all
	seen    map[string]bool // extractor + id (+ URL when the id is a file name) of listed videos
	visited map[string]bool // playlist URLs already listed
	out     []ports.Entry
	// unusable counts entries without a URL.
	unusable int
}

func (c *collector) resolve(ctx context.Context, url string, depth int) error {
	if c.visited[url] {
		return nil
	}
	if depth > maxNesting {
		return fmt.Errorf("%w: playlists nested more than %d levels deep at %s", domain.ErrUnsupportedURL, maxNesting, url)
	}
	c.visited[url] = true
	args := []string{"--flat-playlist", "-J", "--no-warnings"}
	if c.limit > 0 {
		args = append(args, "-I", fmt.Sprintf("1:%d", c.limit))
	}
	out, err := c.r.extract(ctx, url, c.opts, args...)
	if err != nil {
		return err
	}
	var root flatEntry
	if err := json.Unmarshal(out, &root); err != nil {
		return fmt.Errorf("%w: yt-dlp listing of %s: %v", domain.ErrInvalidInfo, url, err)
	}
	if err := c.walk(ctx, &root, depth); err != nil {
		return err
	}
	if depth == 0 && len(c.out) == 1 && root.isVideo() {
		if info, err := domain.ParseInfo(out); err == nil {
			c.out[0].Info = &info
		}
	}
	return nil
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
		// A section missing further down must not make the whole link look
		// like one.
		if err := c.resolve(ctx, e.URL, depth+1); !errors.Is(err, domain.ErrSectionMissing) {
			return err
		}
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
	return strings.HasSuffix(key, "tab") || strings.Contains(key, "playlist") || key == "twitchcollection" ||
		strings.Contains(e.URL, "/playlist?list=")
}

// isVideo reports whether e is the complete metadata of a video and not a
// reference to one or a listing.
func (e *flatEntry) isVideo() bool {
	return e.Entries == nil && (e.Type == "" || e.Type == "video")
}

func (c *collector) add(e *flatEntry) {
	entry := ports.Entry{
		ID: e.ID, Extractor: e.Extractor, URL: firstNonEmpty(e.WebpageURL, e.URL, e.OriginalURL), Title: e.Title,
		Duration: time.Duration(e.Duration),
	}
	if entry.Extractor == "" {
		// Flat entries carry only the extractor key ("Youtube"); its lowercase
		// form equals the extractor name for the common sites.
		entry.Extractor = strings.ToLower(e.IEKey)
	}
	if entry.URL == "" {
		c.unusable++
		return
	}
	entry = twitchEntry(entry, e)
	if entry.ID == "" {
		entry.ID = idFromURL(entry.URL)
	}
	key := entry.Extractor + "\x00" + entry.ID
	if domain.NamedByFile(entry.Extractor) {
		key += "\x00" + entry.URL // many videos are called "video" or "index"
	}
	if c.seen[key] {
		return
	}
	c.seen[key] = true
	c.out = append(c.out, entry)
}

// idFromURL derives a stable ID for a video that is listed without one, as
// podcast feeds and Niconico channels do. It is a hash and not the last part
// of the URL, because two videos may share that part (".../1/index.html").
func idFromURL(url string) string {
	return fmt.Sprintf("url-%x", sha256.Sum256([]byte(url)))[:20]
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
