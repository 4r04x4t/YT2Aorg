package wire

import (
	"context"
	"fmt"
	"sync"

	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type channelService struct {
	*app.ChannelManager
	close func() error
}

func (s *channelService) Close() error { return s.close() }

func (w *wiring) newChannelService(
	ctx context.Context,
	cfg config.Config,
	paths config.Paths,
) (cli.ChannelService, error) {
	store, err := w.openJobs(ctx, cfg, paths)
	if err != nil {
		return nil, err
	}
	resolver := &lazyResolver{new: func(ctx context.Context) (ports.Resolver, error) {
		return w.newYtDlp(ctx, cfg, paths)
	}}
	shared := w.localAccess(store, cfg)
	return &channelService{
		ChannelManager: &app.ChannelManager{
			Channels: store,
			Resolver: &scopedResolver{inner: resolver, fetch: shared.previewFetch, owner: domain.LocalAccessOwner},
			Fetch: domain.FetchOptions{
				CookiesFile:   cfg.Cookies,
				Proxy:         cfg.Proxy,
				Streams:       domain.StreamMode(cfg.Streams),
				SleepRequests: cfg.RateLimit.SleepRequests.Std(),
			},
			Now: w.sys.Now,
		},
		close: store.Close,
	}, nil
}

type scopedResolver struct {
	inner ports.Resolver
	fetch func(context.Context, int64, string, domain.FetchOptions) (domain.FetchOptions, error)
	owner int64
}

func (r *scopedResolver) Entries(ctx context.Context, url string, options domain.FetchOptions) ([]ports.Entry, error) {
	fetch, err := r.fetch(ctx, r.owner, url, options)
	if err != nil {
		return nil, err
	}
	return r.inner.Entries(ctx, url, fetch)
}

func (r *scopedResolver) Probe(ctx context.Context, url string, options domain.FetchOptions) (domain.Info, error) {
	fetch, err := r.fetch(ctx, r.owner, url, options)
	if err != nil {
		return domain.Info{}, err
	}
	return r.inner.Probe(ctx, url, fetch)
}

type lazyResolver struct {
	new  func(context.Context) (ports.Resolver, error)
	once sync.Once
	real ports.Resolver
	err  error
}

func (l *lazyResolver) Entries(
	ctx context.Context,
	url string,
	options domain.FetchOptions,
) ([]ports.Entry, error) {
	resolver, err := l.get(ctx)
	if err != nil {
		return nil, err
	}
	return resolver.Entries(ctx, url, options)
}

func (l *lazyResolver) Probe(
	ctx context.Context,
	url string,
	options domain.FetchOptions,
) (domain.Info, error) {
	resolver, err := l.get(ctx)
	if err != nil {
		return domain.Info{}, err
	}
	return resolver.Probe(ctx, url, options)
}

func (l *lazyResolver) get(ctx context.Context) (ports.Resolver, error) {
	l.once.Do(func() {
		l.real, l.err = l.new(ctx)
	})
	if l.err != nil {
		return nil, fmt.Errorf("open channel resolver: %w", l.err)
	}
	return l.real, nil
}

var (
	_ cli.ChannelService = (*channelService)(nil)
	_ ports.Resolver     = (*lazyResolver)(nil)
	_ ports.Resolver     = (*scopedResolver)(nil)
)
