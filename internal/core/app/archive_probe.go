package app

import (
	"context"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// probeLifetime is how long the metadata of a video may be used for its download.
// Its media links live for hours on most sites. The limit is shorter because the
// video may be withdrawn while it waits for room on the disk, and then it must
// not be published any more.
const probeLifetime = 15 * time.Minute

// probedInfo is the metadata of a video, when it was read, and with which login.
type probedInfo struct {
	info  domain.Info
	at    time.Time
	login domain.FetchOptions
}

func (p *probedInfo) fresh() bool {
	return p != nil && time.Since(p.at) < probeLifetime
}

// readWith reports whether the metadata is what a request with this login gets.
func (p *probedInfo) readWith(fetch domain.FetchOptions) bool {
	return p.fresh() && p.login.Session == fetch.Session && p.login.CookiesFile == fetch.CookiesFile
}

// probe returns the metadata of a video and remembers it for the download. This
// is where the contact with the site begins. The page is not read again when the
// listing had to read it a moment ago with the same login; what the site shows to
// others is another question.
func (a *Archiver) probe(ctx context.Context, url string, fetch domain.FetchOptions, opts *Options) (domain.Info, error) {
	if opts.approach != nil {
		if err := opts.approach(ctx); err != nil {
			return domain.Info{}, err
		}
	}
	if !opts.probed.readWith(fetch) {
		opts.probed = nil
		info, err := a.Resolver.Probe(ctx, url, fetch)
		if err != nil {
			return domain.Info{}, fmt.Errorf("read metadata: %w", err)
		}
		opts.probed = &probedInfo{info: info, at: time.Now(), login: fetch}
	}
	return opts.probed.info, nil
}

// fetch downloads a video, from its metadata when that was just read and the
// downloader can use it.
func (a *Archiver) fetch(ctx context.Context, url, dir string, opts Options) (ports.Download, error) {
	if downloader, ok := a.Downloader.(ports.ProbedDownloader); ok && opts.probed.readWith(opts.Fetch) {
		return downloader.DownloadProbed(ctx, url, opts.probed.info, dir, opts.Fetch)
	}
	return a.Downloader.Download(ctx, url, dir, opts.Fetch)
}
