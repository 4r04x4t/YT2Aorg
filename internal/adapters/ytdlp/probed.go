package ytdlp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// DownloadProbed implements ports.ProbedDownloader with yt-dlp's
// --load-info-json, which skips the page and the player. Links that the site
// gives out for one use only, or that have expired, fail before any media has
// arrived; the page is then read again as Download does.
func (r *Runner) DownloadProbed(
	ctx context.Context, url string, info domain.Info, dir string, opts domain.FetchOptions,
) (ports.Download, error) {
	doc, err := loadable(info.Raw, opts.Mode())
	if err != nil {
		return r.Download(ctx, url, dir, opts)
	}
	path, err := r.writeInfo(dir, doc)
	if err != nil {
		return ports.Download{}, err
	}
	defer func() { _ = os.Remove(path) }()
	dl, started, err := r.download(ctx, url, dir, opts, "--load-info-json", path)
	if started || !linksRefused(err) || ctx.Err() != nil {
		return dl, err
	}
	if err := emptyDir(dir); err != nil {
		return ports.Download{}, fmt.Errorf("remove the files of the first try: %w", err)
	}
	return r.Download(ctx, url, dir, opts)
}

// linksRefused reports whether err may be the fault of the media links alone. A
// site that asks for a bot check or limits the requests is left in peace.
func linksRefused(err error) bool {
	var ytErr *Error
	if !errors.As(err, &ytErr) {
		return false
	}
	return !errors.Is(ytErr.Kind, domain.ErrBotCheck) || strings.Contains(normalize(ytErr.Message), "http error 403")
}

// loadable returns the document that yt-dlp loads. Probe chose formats to be
// joined, and yt-dlp left their common properties in the document. For separate
// streams each file gets its own; what is left over, such as the size of both
// together, would end up in the info.json of the item.
func loadable(raw []byte, mode domain.StreamMode) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrInvalidInfo, err)
	}
	var formats []json.RawMessage
	if mode != domain.StreamsSeparate || json.Unmarshal(doc["formats"], &formats) != nil || len(formats) == 0 {
		return raw, nil
	}
	for _, key := range []string{
		"format", "format_id", "format_note", "ext", "protocol", "language", "filesize", "filesize_approx", "tbr",
		"width", "height", "resolution", "fps", "dynamic_range", "vcodec", "vbr", "stretched_ratio", "aspect_ratio",
		"acodec", "abr", "asr", "audio_channels",
	} {
		delete(doc, key)
	}
	return json.Marshal(doc)
}

// emptyDir removes everything in dir but the hidden files. Those belong to the
// owner of the directory: the lock file in it tells other runs that it is in use.
func emptyDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var failed error
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		failed = errors.Join(failed, os.RemoveAll(filepath.Join(dir, entry.Name())))
	}
	return failed
}
