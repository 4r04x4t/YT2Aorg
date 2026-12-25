package access

import (
	"context"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Resolver returns a resolver that looks links up on behalf of visitor: when the
// site refuses a request, it is repeated with one of the visitor's sessions. It
// decides nothing, so it is meant for previews and lists. The archiver and the
// recorder use Visit.Look.
func (g *Guard) Resolver(inner ports.Resolver, visitor Visitor) ports.Resolver {
	if g == nil || inner == nil {
		return inner
	}
	return &resolver{inner: inner, visit: g.Visit(visitor)}
}

type resolver struct {
	inner ports.Resolver
	visit *Visit
}

// Entries implements ports.Resolver.
func (r *resolver) Entries(ctx context.Context, url string, fetch domain.FetchOptions) (entries []ports.Entry, err error) {
	_, err = r.visit.Do(ctx, url, fetch, func(ctx context.Context, fetch domain.FetchOptions) (err error) {
		entries, err = r.inner.Entries(ctx, url, fetch)
		return err
	})
	if err == nil && len(entries) == 1 {
		r.visit.Follow(url, entries[0].URL)
	}
	return entries, err
}

// Probe implements ports.Resolver.
func (r *resolver) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (info domain.Info, err error) {
	_, err = r.visit.Do(ctx, url, fetch, func(ctx context.Context, fetch domain.FetchOptions) (err error) {
		info, err = r.inner.Probe(ctx, url, fetch)
		return err
	})
	return info, err
}
