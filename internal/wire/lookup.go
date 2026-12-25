package wire

import (
	"context"
	"fmt"
	"sync"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// lookup is the resolver of the bot, the web interface and the observer. It
// needs yt-dlp but no archive.org keys, and opens login sessions with files. Unlike lazyResolver it remembers only
// success, so that it works as soon as yt-dlp was installed.
type lookup struct {
	new func(context.Context) (ports.Resolver, error)

	mu   sync.Mutex
	real ports.Resolver
}

func (w *wiring) newLookupResolver(cfg config.Config, paths config.Paths, files ports.SessionFiles) *lookup {
	return &lookup{new: func(ctx context.Context) (ports.Resolver, error) {
		// yt-dlp's private proxy file needs the work directory.
		workDir, err := w.workDir(cfg, paths)
		if err != nil {
			return nil, err
		}
		if err := ensureDirs(workDir); err != nil {
			return nil, err
		}
		return w.newLookup(ctx, cfg, paths, files)
	}}
}

func (l *lookup) get(ctx context.Context) (ports.Resolver, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.real != nil {
		return l.real, nil
	}
	real, err := l.new(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", app.ErrNotReady, err)
	}
	l.real = real
	return real, nil
}

// Entries implements ports.Resolver.
func (l *lookup) Entries(ctx context.Context, url string, options domain.FetchOptions) ([]ports.Entry, error) {
	resolver, err := l.get(ctx)
	if err != nil {
		return nil, err
	}
	return resolver.Entries(ctx, url, options)
}

// Probe implements ports.Resolver.
func (l *lookup) Probe(ctx context.Context, url string, options domain.FetchOptions) (domain.Info, error) {
	resolver, err := l.get(ctx)
	if err != nil {
		return domain.Info{}, err
	}
	return resolver.Probe(ctx, url, options)
}

// CheckChannel implements the question of the channel manager for the server.
func (l *lookup) CheckChannel(ctx context.Context, login string, options domain.FetchOptions) error {
	resolver, err := l.get(ctx)
	if err != nil {
		return err
	}
	return checkTwitchChannel(ctx, resolver, login, options)
}

var _ ports.Resolver = (*lookup)(nil)
