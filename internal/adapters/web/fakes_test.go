package web

import (
	"bytes"
	"context"
	"sync"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// lockedBuffer collects logs from several goroutines.
type lockedBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (b *lockedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(data)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

// fakeResolver answers lookups without a network.
type fakeResolver struct {
	mu   sync.Mutex
	info func(url string) (domain.Info, error)
	wait chan struct{}
	list map[string][]ports.Entry
	// lists, when set, answers for every address.
	lists func(url string) []ports.Entry
	urls  []string
	// logins counts the lookups that had a login session.
	logins int
}

func (r *fakeResolver) sessions() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.logins
}

func (r *fakeResolver) Entries(ctx context.Context, url string, _ domain.FetchOptions) ([]ports.Entry, error) {
	r.mu.Lock()
	entries, known := r.list[url]
	if r.lists != nil {
		entries, known = r.lists(url), true
	}
	r.mu.Unlock()
	if known {
		return entries, ctx.Err()
	}
	return []ports.Entry{{ID: "one", URL: url}}, ctx.Err()
}

func (r *fakeResolver) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	r.mu.Lock()
	if !fetch.Session.IsZero() {
		r.logins++
	}
	r.urls = append(r.urls, url)
	wait, info := r.wait, r.info
	r.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return domain.Info{}, ctx.Err()
		}
	}
	if info != nil {
		return info(url)
	}
	return domain.Info{
		ID: "id", Extractor: "youtube", WebpageURL: url, Title: "Title of " + url, Availability: "public",
		Duration: 60, Filesize: 1000, ChannelID: exampleChannel,
	}, nil
}

// fakeVault keeps the keys in memory and answers like archive.org.
type fakeVault struct {
	mu          sync.Mutex
	access      string
	environment bool
	checkErr    error
	saveErr     error
	checks      int
}

func (v *fakeVault) Place() ports.KeyPlace {
	v.mu.Lock()
	defer v.mu.Unlock()
	place := ports.KeyPlace{Present: v.access != "" || v.environment, Environment: v.environment}
	if !v.environment {
		place.Path = "/var/lib/yt2aorg/ia.ini"
	}
	return place
}

func (v *fakeVault) Check(context.Context, string, string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.checks++
	return v.checkErr
}

func (v *fakeVault) Save(_ context.Context, access, _ string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.saveErr == nil {
		v.access = access
	}
	return "/var/lib/yt2aorg/ia.ini", v.saveErr
}

func (v *fakeVault) Reload(context.Context) (bool, error) { return false, nil }

// fakeHold is a queue hold that a test sets.
type fakeHold struct {
	mu    sync.Mutex
	state string
}

func (h *fakeHold) Lift() { h.set("") }

func (h *fakeHold) set(state string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.state = state
}

func (h *fakeHold) State() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state
}
