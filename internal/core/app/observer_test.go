package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type fakeChannelFeed struct {
	feeds map[string]ports.ChannelFeedResult
	etag  string
	mod   string
	calls int
}

type accessObserverResolver struct {
	fetches []domain.FetchOptions
}

type coolingBackfillResolver struct {
	ports.Resolver
	store *sqlstore.Store
	until time.Time
	calls int
}

type mutatingChannelFeed struct {
	change func(context.Context) error
	item   ports.ChannelFeedItem
}

type mutatingObserverArchive struct {
	ports.Archive
	change func(context.Context) error
}

func (a mutatingObserverArchive) Find(ctx context.Context, _ domain.Info) (domain.ExistingItem, bool, error) {
	return domain.ExistingItem{}, false, a.change(ctx)
}

type mutatingBackfillResolver struct {
	ports.Resolver
	change func(context.Context) error
}

func (r mutatingBackfillResolver) Entries(ctx context.Context, _ string, _ domain.FetchOptions) ([]ports.Entry, error) {
	if err := r.change(ctx); err != nil {
		return nil, err
	}
	return []ports.Entry{{ID: "one", URL: "https://example.test/one"}}, nil
}

func (f mutatingChannelFeed) Fetch(ctx context.Context, _ domain.Channel, _, _ string) (ports.ChannelFeedResult, error) {
	if err := f.change(ctx); err != nil {
		return ports.ChannelFeedResult{}, err
	}
	return ports.ChannelFeedResult{ETag: `"new"`, Items: []ports.ChannelFeedItem{f.item}}, nil
}

type trackingBackfillResolver struct {
	*fakeResolver
	calls []string
	fail  map[string]error
}

func (r *trackingBackfillResolver) Entries(ctx context.Context, url string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	r.calls = append(r.calls, url)
	if err := r.fail[url]; err != nil {
		return nil, err
	}
	return r.fakeResolver.Entries(ctx, url, fetch)
}

func (r *coolingBackfillResolver) Entries(ctx context.Context, _ string, _ domain.FetchOptions) ([]ports.Entry, error) {
	r.calls++
	if err := r.store.PauseSite(ctx, "youtube.com", r.until); err != nil {
		return nil, err
	}
	return nil, nil
}

func (r *accessObserverResolver) Entries(_ context.Context, _ string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	r.fetches = append(r.fetches, fetch)
	return []ports.Entry{{ID: "video", Extractor: "youtube", URL: videoURL}}, nil
}

func (r *accessObserverResolver) Probe(_ context.Context, _ string, fetch domain.FetchOptions) (domain.Info, error) {
	r.fetches = append(r.fetches, fetch)
	return domain.Info{ID: "video", Extractor: "youtube", WebpageURL: videoURL, Availability: "public"}, nil
}

func TestObserverUsesChannelAccessWithoutPersistingSecrets(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	channel.UserID = 42
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	resolver := &accessObserverResolver{}
	observer := Observer{
		Channels: store, Jobs: store, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
		FetchForChannel: func(_ context.Context, got domain.Channel, fetch domain.FetchOptions) (domain.FetchOptions, error) {
			if got.ID != channel.ID || got.UserID != 42 {
				t.Fatal("wrong owner or channel selected for discovery")
			}
			fetch.CookieData = []byte("private-cookie")
			fetch.Proxy = "http://private-proxy"
			return fetch, nil
		},
	}
	report := mustObserverScan(t, &observer)
	requireObserverCounts(t, report, 1)
	if len(resolver.fetches) < 2 {
		t.Fatal("expected discovery and probe calls")
	}
	for _, fetch := range resolver.fetches {
		if string(fetch.CookieData) != "private-cookie" || fetch.Proxy != "http://private-proxy" {
			t.Fatal("channel access was not passed to discovery")
		}
	}
	jobs := mustObserverJobs(t, store)
	if len(jobs) != 1 || jobs[0].Options.ChannelID != channel.ID ||
		len(jobs[0].Options.Fetch.CookieData) != 0 || jobs[0].Options.Fetch.Proxy != "" {
		t.Fatal("job lost its scope or persisted channel credentials")
	}
}

func TestObserverStopsChannelScanOnAccessError(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	if err := store.UpsertChannel(t.Context(), observerChannel(now)); err != nil {
		t.Fatal(err)
	}
	resolver := &accessObserverResolver{}
	expected := errors.New("access store unavailable")
	observer := Observer{
		Channels: store, Jobs: store, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
		FetchForChannel: func(context.Context, domain.Channel, domain.FetchOptions) (domain.FetchOptions, error) {
			return domain.FetchOptions{}, expected
		},
	}
	if _, err := observer.Scan(t.Context()); !errors.Is(err, expected) {
		t.Fatalf("scan error = %v", err)
	}
	if len(resolver.fetches) != 0 || len(mustObserverJobs(t, store)) != 0 {
		t.Fatal("channel scan continued without its configured access")
	}
}

func TestObserverDoesNotUndoConcurrentChannelChanges(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"pause", "delete", "replace"} {
		t.Run(mode, func(t *testing.T) {
			now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
			store := openDispatchStore(t, func() time.Time { return now })
			channel := observerChannel(now)
			channel.UserID = 7
			channel.FeedETag = `"old"`
			if err := store.CreateChannel(t.Context(), channel); err != nil {
				t.Fatal(err)
			}
			original := mustObserverChannel(t, store, channel.ID)
			feed := mutatingChannelFeed{
				item: ports.ChannelFeedItem{ID: "one", URL: "https://example.test/one"},
				change: func(ctx context.Context) error {
					if mode == "pause" {
						return store.SetChannelPaused(ctx, channel.ID, true)
					}
					if err := store.DeleteChannel(ctx, channel.ID); err != nil {
						return err
					}
					if mode == "replace" {
						channel.UserID = 8
						return store.CreateChannel(ctx, channel)
					}
					return nil
				},
			}
			observer := Observer{
				Channels: store, Jobs: store, Feed: feed, Resolver: observerResolver(nil),
				Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
				Now:     func() time.Time { return now },
			}
			_, err := observer.Scan(t.Context())
			want := domain.ErrChannelChanged
			if mode == "delete" {
				want = domain.ErrChannelNotFound
			}
			if !errors.Is(err, want) || len(mustObserverJobs(t, store)) != 0 {
				t.Fatalf("scan after %s = %v", mode, err)
			}
			assertObserverChannelChange(t, store, original, mode)
		})
	}
}

func assertObserverChannelChange(t *testing.T, store *sqlstore.Store, original domain.Channel, mode string) {
	t.Helper()
	current, err := store.GetChannel(t.Context(), original.ID)
	if mode == "delete" {
		if !errors.Is(err, domain.ErrChannelNotFound) {
			t.Fatalf("deleted channel was restored: %+v, %v", current, err)
		}
		return
	}
	if err != nil || current.FeedETag != `"old"` ||
		(mode == "pause" && !current.Paused) ||
		(mode == "replace" && (current.UserID != 8 || current.Generation == original.Generation)) {
		t.Fatalf("concurrent change lost: %+v, %v", current, err)
	}
	pending, err := store.ListPendingChannelItems(t.Context(), original.ID, 0)
	if err != nil || len(pending) != 0 {
		t.Fatalf("stale scan saved items: %+v, %v", pending, err)
	}
}

func TestObserverDoesNotEnqueueAfterConcurrentPause(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	item := ports.ChannelFeedItem{ID: "one", URL: "https://example.test/one"}
	observer := Observer{
		Channels: store, Jobs: store,
		Feed: &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
			channel.ID: {Items: []ports.ChannelFeedItem{item}},
		}},
		Resolver: observerResolver(map[string]domain.Info{
			item.URL: {ID: item.ID, WebpageURL: item.URL, Availability: "public"},
		}),
		Archive: mutatingObserverArchive{change: func(ctx context.Context) error {
			return store.SetChannelPaused(ctx, channel.ID, true)
		}},
		Now: func() time.Time { return now },
	}
	_, err := observer.Scan(t.Context())
	if !errors.Is(err, domain.ErrChannelChanged) || len(mustObserverJobs(t, store)) != 0 {
		t.Fatalf("scan enqueued after pause: %v", err)
	}
	if current := mustObserverChannel(t, store, channel.ID); !current.Paused || current.DailyVideoCount != 0 {
		t.Fatalf("pause or counters lost: %+v", current)
	}
}

func TestObserverBackfillDoesNotWriteToReplacement(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	channel.UserID = 7
	if err := store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	original := mustObserverChannel(t, store, channel.ID)
	observer := Observer{
		Channels: store, Jobs: store,
		Resolver: mutatingBackfillResolver{change: func(ctx context.Context) error {
			if err := store.DeleteChannel(ctx, channel.ID); err != nil {
				return err
			}
			channel.UserID = 8
			return store.CreateChannel(ctx, channel)
		}},
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	_, err := observer.Scan(t.Context())
	if !errors.Is(err, domain.ErrChannelChanged) {
		t.Fatalf("scan after replacement = %v", err)
	}
	replacement := mustObserverChannel(t, store, channel.ID)
	pending, pendingErr := store.ListPendingChannelItems(t.Context(), channel.ID, 0)
	checks, checksErr := store.ListChannelBackfillChecks(t.Context(), channel.ID)
	if replacement.UserID != 8 || replacement.Generation == original.Generation ||
		pendingErr != nil || checksErr != nil || len(pending) != 0 || len(checks) != 0 ||
		len(mustObserverJobs(t, store)) != 0 {
		t.Fatalf("replacement received stale work: channel=%+v pending=%v checks=%v errors=%v,%v",
			replacement, pending, checks, pendingErr, checksErr)
	}
}

func (f *fakeChannelFeed) Fetch(
	_ context.Context,
	channel domain.Channel,
	etag, modified string,
) (ports.ChannelFeedResult, error) {
	f.calls++
	f.etag = etag
	f.mod = modified
	return f.feeds[channel.ID], nil
}

type conditionalChannelFeed struct {
	result ports.ChannelFeedResult
}

type failingPendingChannelStore struct {
	ports.ChannelStore
	err error
}

type failingCooldownStore struct {
	ports.JobStore
	err error
}

func (s failingCooldownStore) PauseSite(context.Context, string, time.Time) error { return s.err }

func (s failingCooldownStore) PausedUntil(context.Context, string) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

func (s failingPendingChannelStore) AddPendingChannelItems(
	context.Context, domain.Channel, []ports.ChannelFeedItem,
) error {
	return s.err
}

func (f *conditionalChannelFeed) Fetch(
	_ context.Context, _ domain.Channel, etag, _ string,
) (ports.ChannelFeedResult, error) {
	if etag != "" && etag == f.result.ETag {
		return ports.ChannelFeedResult{ETag: etag, NotModified: true}, nil
	}
	return f.result, nil
}

func TestObserverRetriesPendingFeedItemsAfterRestart(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, path := openObserverStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	url := "https://example.test/temporary-error"
	feed := &conditionalChannelFeed{result: ports.ChannelFeedResult{
		ETag: `"v1"`, Items: []ports.ChannelFeedItem{{ID: "one", URL: url, PublishedAt: now}},
	}}
	resolver := observerResolver(map[string]domain.Info{
		url: {ID: "one", Extractor: "generic", WebpageURL: url, Availability: "public"},
	})
	resolver.probeErr = map[string]error{url: errors.New("temporary probe failure")}
	observer := Observer{
		Channels: store, Jobs: store, Feed: feed, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	if _, err := observer.Scan(t.Context()); err == nil {
		t.Fatal("expected transient probe error")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	reopened, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	observer.Channels, observer.Jobs = reopened, reopened
	delete(resolver.probeErr, url)
	report := mustObserverScan(t, &observer)
	if report.Queued != 1 || len(mustObserverJobs(t, reopened)) != 1 {
		t.Fatalf("pending item was not queued after a 304: %+v", report)
	}
	pending, err := reopened.ListPendingChannelItems(t.Context(), channel.ID, 0)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending items after success = %+v, %v", pending, err)
	}
}

func TestObserverDoesNotAdvanceFeedValidatorsWhenPendingSaveFails(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	channel.FeedETag = `"old"`
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	pendingErr := errors.New("pending store unavailable")
	observer := Observer{
		Channels: failingPendingChannelStore{ChannelStore: store, err: pendingErr}, Jobs: store,
		Feed: &conditionalChannelFeed{result: ports.ChannelFeedResult{
			ETag: `"new"`, Items: []ports.ChannelFeedItem{{ID: "one", URL: "https://example.test/one"}},
		}},
		Resolver: observerResolver(nil), Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now: func() time.Time { return now },
	}
	if _, err := observer.Scan(t.Context()); !errors.Is(err, pendingErr) {
		t.Fatalf("scan error = %v", err)
	}
	if got := mustObserverChannel(t, store, channel.ID); got.FeedETag != channel.FeedETag {
		t.Fatalf("validators advanced after pending save failed: %+v", got)
	}
}

func TestObserverRetainsQuotaDeferredItemsWhenFeedChanges(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, path := openObserverStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	channel.Options.DailyVideos = 1
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	first, second := "https://example.test/one", "https://example.test/two"
	feed := &conditionalChannelFeed{result: ports.ChannelFeedResult{
		ETag: `"v1"`, Items: []ports.ChannelFeedItem{
			{ID: "one", URL: first, PublishedAt: now},
			{ID: "two", URL: second, PublishedAt: now},
		},
	}}
	resolver := observerResolver(map[string]domain.Info{
		first:  {ID: "one", Extractor: "generic", WebpageURL: first, Availability: "public"},
		second: {ID: "two", Extractor: "generic", WebpageURL: second, Availability: "public"},
	})
	observer := Observer{
		Channels: store, Jobs: store, Feed: feed, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	if report := mustObserverScan(t, &observer); report.Queued != 1 {
		t.Fatalf("first scan = %+v", report)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(24 * time.Hour)
	feed.result = ports.ChannelFeedResult{ETag: `"v2"`}
	reopened, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	observer.Channels, observer.Jobs = reopened, reopened
	report := mustObserverScan(t, &observer)
	jobs := mustObserverJobs(t, reopened)
	if report.Queued != 1 || len(jobs) != 2 {
		t.Fatalf("deferred item was lost when the feed changed: report=%+v jobs=%+v", report, jobs)
	}
	pending, err := reopened.ListPendingChannelItems(t.Context(), channel.ID, 0)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending items after success = %+v, %v", pending, err)
	}
}

func TestObserverProcessesPendingItemsWhenFeedFails(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	url := "https://example.test/video"
	channel = mustObserverChannel(t, store, channel.ID)
	if err := store.AddPendingChannelItems(t.Context(), channel, []ports.ChannelFeedItem{{ID: "one", URL: url}}); err != nil {
		t.Fatal(err)
	}
	feedErr := errors.New("feed unavailable")
	observer := Observer{
		Channels: store, Jobs: store, Feed: failingChannelFeed{err: feedErr},
		Resolver: observerResolver(map[string]domain.Info{
			url: {ID: "one", Extractor: "generic", WebpageURL: url, Availability: "public"},
		}),
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	report, err := observer.Scan(t.Context())
	if !errors.Is(err, feedErr) || report.Queued != 1 || len(mustObserverJobs(t, store)) != 1 {
		t.Fatalf("feed failure blocked pending work: report=%+v error=%v", report, err)
	}
}

func TestObserverProcessesPendingItemsBeyondFirstPage(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	resolver := observerResolver(map[string]domain.Info{})
	resolver.probeErr = make(map[string]error)
	probeErr := errors.New("temporary failure")
	items := make([]ports.ChannelFeedItem, 0, 201)
	for i := 0; i < 200; i++ {
		url := fmt.Sprintf("https://example.test/failure-%d", i)
		items = append(items, ports.ChannelFeedItem{ID: fmt.Sprint(i), URL: url})
		resolver.probeErr[url] = probeErr
	}
	last := "https://example.test/last"
	items = append(items, ports.ChannelFeedItem{ID: "last", URL: last})
	resolver.infos[last] = domain.Info{ID: "last", Extractor: "generic", WebpageURL: last, Availability: "public"}
	observer := Observer{
		Channels: store, Jobs: store,
		Feed:     &conditionalChannelFeed{result: ports.ChannelFeedResult{ETag: `"v1"`, Items: items}},
		Resolver: resolver, Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now: func() time.Time { return now },
	}
	report, err := observer.Scan(t.Context())
	if !errors.Is(err, probeErr) || report.Queued != 1 || len(mustObserverJobs(t, store)) != 1 {
		t.Fatalf("later pending item was starved: report=%+v error=%v", report, err)
	}
}

func TestObserverStopsProbingChannelAfterBotCheck(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	first, second := "https://example.test/one", "https://example.test/two"
	resolver := observerResolver(map[string]domain.Info{})
	resolver.probeErr = map[string]error{first: domain.ErrBotCheck}
	observer := Observer{
		Channels: store, Jobs: store,
		Feed: &conditionalChannelFeed{result: ports.ChannelFeedResult{ETag: `"v1"`, Items: []ports.ChannelFeedItem{
			{ID: "one", URL: first}, {ID: "two", URL: second},
		}}},
		Resolver: resolver, Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now: func() time.Time { return now },
	}
	if _, err := observer.Scan(t.Context()); !errors.Is(err, domain.ErrBotCheck) {
		t.Fatalf("scan error = %v", err)
	}
	if len(resolver.probed) != 1 || resolver.probed[0] != first {
		t.Fatalf("probes after bot check = %v", resolver.probed)
	}
	pending, err := store.ListPendingChannelItems(t.Context(), channel.ID, 0)
	if err != nil || len(pending) != 2 {
		t.Fatalf("bot-check pending items = %+v, %v", pending, err)
	}
}

func TestObserverSharesBotCheckCooldownAcrossChannelsAndRestart(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, path := openObserverStore(t, func() time.Time { return now })
	first := observerChannel(now)
	second := observerChannel(now)
	second.ID = "UC0000000000000000000002"
	second.URL = "https://www.youtube.com/channel/" + second.ID
	other := observerChannel(now)
	other.ID = "another-site"
	other.URL = "https://example.org/channel"
	for _, channel := range []domain.Channel{first, second, other} {
		if err := store.UpsertChannel(t.Context(), channel); err != nil {
			t.Fatal(err)
		}
	}
	firstURL, secondURL := "https://www.youtube.com/watch?v=one", "https://www.youtube.com/watch?v=two"
	feed := &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
		first.ID:  {Items: []ports.ChannelFeedItem{{ID: "one", URL: firstURL}}},
		second.ID: {Items: []ports.ChannelFeedItem{{ID: "two", URL: secondURL}}},
	}}
	resolver := observerResolver(map[string]domain.Info{
		firstURL:  {ID: "one", Extractor: "youtube", WebpageURL: firstURL, Availability: "public"},
		secondURL: {ID: "two", Extractor: "youtube", WebpageURL: secondURL, Availability: "public"},
	})
	resolver.probeErr = map[string]error{firstURL: domain.ErrBotCheck, secondURL: domain.ErrBotCheck}
	shared := &SiteCooldown{}
	observer := Observer{
		Channels: store, Jobs: store, Feed: feed, Resolver: resolver, Cooldown: shared,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	if report, err := observer.Scan(t.Context()); !errors.Is(err, domain.ErrBotCheck) || report.Checked != 2 {
		t.Fatalf("scan report = %+v, error = %v", report, err)
	}
	if feed.calls != 1 || len(resolver.probed) != 1 {
		t.Fatalf("same-site requests after bot check: feeds=%d probes=%v", feed.calls, resolver.probed)
	}
	until := assertWorkerSiteCooldown(t, store, shared, now, firstURL)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	observer.Channels, observer.Jobs, observer.Cooldown = reopened, reopened, &SiteCooldown{}
	if _, err := observer.Scan(t.Context()); err != nil {
		t.Fatal(err)
	}
	if feed.calls != 1 {
		t.Fatalf("feed was fetched during restored cooldown: %d", feed.calls)
	}
	now = until.Add(time.Second)
	resolver.probeErr = nil
	if report := mustObserverScan(t, &observer); report.Queued != 2 {
		t.Fatalf("channels did not resume after cooldown: %+v", report)
	}
}

func assertWorkerSiteCooldown(t *testing.T, store *sqlstore.Store, shared *SiteCooldown, now time.Time, url string) time.Time {
	t.Helper()
	until, ok, err := store.PausedUntil(t.Context(), "youtube.com")
	if err != nil || !ok || !until.After(now) {
		t.Fatalf("durable cooldown = %v, %v, %v", until, ok, err)
	}
	dispatcher := Dispatcher{Store: store, Cooldown: shared, Now: func() time.Time { return now }}
	if got, paused, err := dispatcher.durablePausedUntil(t.Context(), url); err != nil || !paused || !got.Equal(until) {
		t.Fatalf("worker cooldown = %v, %v, %v", got, paused, err)
	}
	return until
}

func TestObserverStopsScanWhenCooldownCannotBePersisted(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	first := observerChannel(now)
	second := observerChannel(now)
	second.ID = "UC0000000000000000000002"
	second.URL = "https://www.youtube.com/channel/" + second.ID
	for _, channel := range []domain.Channel{first, second} {
		if err := store.UpsertChannel(t.Context(), channel); err != nil {
			t.Fatal(err)
		}
	}
	url := "https://www.youtube.com/watch?v=one"
	feed := &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
		first.ID:  {Items: []ports.ChannelFeedItem{{ID: "one", URL: url}}},
		second.ID: {Items: []ports.ChannelFeedItem{{ID: "one", URL: url}}},
	}}
	resolver := observerResolver(nil)
	resolver.probeErr = map[string]error{url: domain.ErrBotCheck}
	writeErr := errors.New("cooldown database failure")
	observer := Observer{
		Channels: store, Jobs: failingCooldownStore{JobStore: store, err: writeErr},
		Feed: feed, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	_, err := observer.Scan(t.Context())
	if !errors.Is(err, domain.ErrBotCheck) || !errors.Is(err, writeErr) || feed.calls != 1 {
		t.Fatalf("failed cooldown did not stop scan: error=%v feeds=%d", err, feed.calls)
	}
}

func TestObserverPausesSiteWhenBackfillHitsBotCheck(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	resolver := observerResolver(nil)
	resolver.entriesErr = domain.ErrBotCheck
	observer := Observer{
		Channels: store, Jobs: store, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	if _, err := observer.Scan(t.Context()); !errors.Is(err, domain.ErrBotCheck) {
		t.Fatalf("backfill error = %v", err)
	}
	if until, ok, err := store.PausedUntil(t.Context(), "youtube.com"); err != nil || !ok || !until.After(now) {
		t.Fatalf("backfill cooldown = %v, %v, %v", until, ok, err)
	}
}

func TestObserverStopsBackfillWhenAnotherWorkerPausesSite(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	resolver := &coolingBackfillResolver{
		Resolver: observerResolver(nil), store: store, until: now.Add(time.Hour),
	}
	observer := Observer{
		Channels: store, Jobs: store, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	if _, err := observer.Scan(t.Context()); err != nil {
		t.Fatal(err)
	}
	if resolver.calls != 1 {
		t.Fatalf("backfill requests after site pause = %d", resolver.calls)
	}
}

func TestDispatcherRefreshesExpiredCachedSiteCooldown(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	until := now.Add(time.Hour)
	if err := store.PauseSite(t.Context(), "youtube.com", until); err != nil {
		t.Fatal(err)
	}
	cache := &SiteCooldown{}
	cache.pause("youtube.com", now.Add(-time.Minute))
	dispatcher := Dispatcher{Store: store, Cooldown: cache, Now: func() time.Time { return now }}
	got, paused, err := dispatcher.durablePausedUntil(t.Context(), "https://www.youtube.com/watch?v=one")
	if err != nil || !paused || !got.Equal(until) {
		t.Fatalf("refreshed cooldown = %v, %v, %v", got, paused, err)
	}
}

func TestObserverQueuesNewVideoOnceAcrossRestarts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, path := openObserverStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	feed := &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
		channel.ID: {
			ETag: `"feed-1"`, LastModified: "Thu, 10 Dec 2026 12:00:00 GMT",
			Items: []ports.ChannelFeedItem{{
				ID: "video-1", URL: "https://www.youtube.com/watch?v=video-1",
				Title: "New video", PublishedAt: now.Add(-2 * time.Hour),
			}},
		},
	}}
	resolver := observerResolver(map[string]domain.Info{
		"https://www.youtube.com/watch?v=video-1": {
			ID: "video-1", Extractor: "youtube",
			WebpageURL: "https://www.youtube.com/watch?v=video-1",
			Title:      "New video", Availability: "public", FilesizeApprox: 1_000,
		},
	})
	observer := Observer{
		Channels: store, Jobs: store, Feed: feed, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Fetch:   domain.FetchOptions{Streams: domain.StreamsMux},
		Now:     func() time.Time { return now },
	}
	report := mustObserverScan(t, &observer)
	requireObserverCounts(t, report, 1)
	jobs := mustObserverJobs(t, store)
	requireObserverJob(t, jobs, channel.Collection, now)
	storedChannel := mustObserverChannel(t, store, channel.ID)
	if storedChannel.FeedETag != `"feed-1"` || storedChannel.LastChecked != now ||
		!storedChannel.NextCheck.After(now) || storedChannel.DailyVideoCount != 1 {
		t.Fatalf("channel = %+v", storedChannel)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	observer.Channels, observer.Jobs = reopened, reopened
	storedChannel.NextCheck = now
	if err := reopened.UpsertChannel(t.Context(), storedChannel); err != nil {
		t.Fatal(err)
	}
	report = mustObserverScan(t, &observer)
	if report.Queued != 0 || report.Skipped == 0 {
		t.Fatalf("restart report = %+v", report)
	}
	jobs = mustObserverJobs(t, reopened)
	if len(jobs) != 1 {
		t.Fatalf("restart queued duplicate: %+v", jobs)
	}
	if jobs[0].Options.ChannelID != channel.ID {
		t.Fatalf("persisted channel = %q, want %q", jobs[0].Options.ChannelID, channel.ID)
	}
}

func TestObserverHonorsScheduleDelayAndDailyLimits(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	channel.NextCheck = now.Add(time.Hour)
	channel.Options.DailyVideos = 1
	channel.Options.Delay = 2 * time.Hour
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	feedItems := []ports.ChannelFeedItem{
		{ID: "one", URL: "https://example.test/one", PublishedAt: now},
		{ID: "two", URL: "https://example.test/two", PublishedAt: now},
	}
	feed := &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{channel.ID: {Items: feedItems}}}
	resolver := observerResolver(map[string]domain.Info{
		feedItems[0].URL: {ID: "one", Extractor: "generic", WebpageURL: feedItems[0].URL, Availability: "public"},
		feedItems[1].URL: {ID: "two", Extractor: "generic", WebpageURL: feedItems[1].URL, Availability: "public"},
	})
	observer := Observer{
		Channels: store, Jobs: store, Feed: feed, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	report := mustObserverScan(t, &observer)
	if report.Checked != 0 || feed.calls != 0 {
		t.Fatalf("future channel scanned: %+v calls %d", report, feed.calls)
	}
	now = channel.NextCheck
	stored := mustObserverChannel(t, store, channel.ID)
	stored.NextCheck = now
	if err := store.UpsertChannel(t.Context(), stored); err != nil {
		t.Fatal(err)
	}
	report = mustObserverScan(t, &observer)
	if report.Queued != 1 || report.Skipped == 0 {
		t.Fatalf("limited report = %+v", report)
	}
	jobs := mustObserverJobs(t, store)
	if len(jobs) != 1 || !jobs[0].NotBefore.Equal(feedItems[0].PublishedAt.Add(2*time.Hour)) {
		t.Fatalf("delayed jobs = %+v", jobs)
	}
	updated := mustObserverChannel(t, store, channel.ID)
	if updated.DailyVideoCount != 1 || updated.DailyDate != now.Format(time.DateOnly) {
		t.Fatalf("daily counter = %+v", updated)
	}
}

func TestObserverSkipsArchiveAndReportsAvailabilityChanges(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	videoURL := "https://www.youtube.com/watch?v=member"
	_, err := store.UpsertObservation(t.Context(), domain.ChannelObservation{
		ChannelID: channel.ID, VideoID: "member", URL: videoURL,
		Availability: "public", PublishedAt: now.Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	feed := &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
		channel.ID: {Items: []ports.ChannelFeedItem{{
			ID: "member", URL: videoURL, PublishedAt: now.Add(-time.Hour),
		}}},
	}}
	resolver := observerResolver(map[string]domain.Info{
		videoURL: {
			ID: "member", Extractor: "youtube", WebpageURL: videoURL,
			Title: "Members video", Availability: "subscriber_only",
		},
	})
	observer := Observer{
		Channels: store, Jobs: store, Feed: feed, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	report, err := observer.Scan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if report.Queued != 0 || report.Changes != 1 || report.Skipped == 0 {
		t.Fatalf("availability report = %+v", report)
	}
	observation, err := store.GetObservation(t.Context(), channel.ID, "member")
	if err != nil {
		t.Fatal(err)
	}
	if observation.Availability != "subscriber_only" {
		t.Fatalf("observation = %+v", observation)
	}

	archiveStore := openDispatchStore(t, func() time.Time { return now })
	archiveChannel := observerChannel(now)
	archiveChannel.ID = "UC0000000000000000000002"
	archiveChannel.URL = "https://www.youtube.com/channel/" + archiveChannel.ID
	if err := archiveStore.UpsertChannel(t.Context(), archiveChannel); err != nil {
		t.Fatal(err)
	}
	observer.Channels, observer.Jobs = archiveStore, archiveStore
	observer.Feed = &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
		archiveChannel.ID: {Items: []ports.ChannelFeedItem{{
			ID: "member", URL: videoURL, PublishedAt: now.Add(-time.Hour),
		}}},
	}}
	observer.Archive = &fakeArchive{existing: map[string]domain.ExistingItem{
		"youtube-member": {
			Identifier: "youtube-member", URL: "https://archive.org/details/youtube-member", HasMedia: true,
		},
	}}
	report, err = observer.Scan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if report.Queued != 0 || report.Skipped != 1 {
		t.Fatalf("archive report = %+v", report)
	}
}

func TestObserverCronAndQuietHours(t *testing.T) {
	t.Parallel()

	location := time.Local
	monday := time.Date(2026, time.December, 14, 9, 0, 0, 0, location)
	next, err := nextCron(monday, "30 9 * * 1-5")
	if err != nil {
		t.Fatal(err)
	}
	if !next.Equal(monday.Add(30 * time.Minute)) {
		t.Fatalf("next cron = %s", next)
	}
	channel := observerChannel(monday)
	channel.Options.Interval = 0
	channel.Options.Cron = "0 12 * * *"
	channel.Options.QuietStart = "12:00"
	channel.Options.QuietEnd = "13:00"
	quiet, until, err := channelCheckTime(channel, monday.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !quiet || until.Hour() != 13 {
		t.Fatalf("quiet = %t until %s", quiet, until)
	}
}

func TestObserverBackfillsEverySelectedSection(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	channel.Options.Backfill = true
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	videoURL := channel.URL + "/videos"
	streamURL := channel.URL + "/streams"
	oneURL := "https://www.youtube.com/watch?v=one"
	twoURL := "https://www.youtube.com/watch?v=two"
	resolver := &fakeResolver{
		entries: map[string][]ports.Entry{
			videoURL:  {{ID: "one", Extractor: "youtube", URL: oneURL}},
			streamURL: {{ID: "one", Extractor: "youtube", URL: oneURL}, {ID: "two", Extractor: "youtube", URL: twoURL}},
		},
		infos: map[string]domain.Info{
			oneURL: {ID: "one", Extractor: "youtube", WebpageURL: oneURL, Availability: "public"},
			twoURL: {ID: "two", Extractor: "youtube", WebpageURL: twoURL, Availability: "public"},
		},
	}
	observer := Observer{
		Channels: store, Jobs: store, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	report := mustObserverScan(t, &observer)
	requireObserverCounts(t, report, 2)
	if jobs := mustObserverJobs(t, store); len(jobs) != 2 {
		t.Fatalf("backfill jobs = %+v", jobs)
	}
}

func TestObserverBackfillScheduleSurvivesPartialFailureAndRestart(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, path := openObserverStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	channel.Options.Backfill = true
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	videos, streams, shorts := channel.URL+"/videos", channel.URL+"/streams", channel.URL+"/shorts"
	one, two, three := "https://example.test/one", "https://example.test/two", "https://example.test/three"
	failure := errors.New("temporary section failure")
	resolver := &trackingBackfillResolver{
		fakeResolver: &fakeResolver{
			entries: map[string][]ports.Entry{
				videos:  {{ID: "one", Extractor: "youtube", URL: one}},
				streams: {{ID: "two", Extractor: "youtube", URL: two}},
				shorts:  {{ID: "three", Extractor: "youtube", URL: three}},
			},
			infos: map[string]domain.Info{
				one:   {ID: "one", Extractor: "youtube", WebpageURL: one, Availability: "public"},
				two:   {ID: "two", Extractor: "youtube", WebpageURL: two, Availability: "public"},
				three: {ID: "three", Extractor: "youtube", WebpageURL: three, Availability: "public"},
			},
		},
		fail: map[string]error{streams: failure},
	}
	observer := Observer{
		Channels: store, Jobs: store, Feed: &conditionalChannelFeed{result: ports.ChannelFeedResult{ETag: `"v1"`}},
		Resolver: resolver, Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now: func() time.Time { return now },
	}
	report, err := observer.Scan(t.Context())
	if !errors.Is(err, failure) || report.Queued != 1 {
		t.Fatalf("partial backfill = %+v, %v", report, err)
	}
	now = now.Add(16 * time.Minute)
	reopened := reopenObserverStore(t, store, path, func() time.Time { return now })
	observer.Channels, observer.Jobs = reopened, reopened
	delete(resolver.fail, streams)
	if report := mustObserverScan(t, &observer); report.Queued != 1 {
		t.Fatalf("backfill retry = %+v", report)
	}
	if len(resolver.calls) != 3 || resolver.calls[0] != videos || resolver.calls[1] != streams || resolver.calls[2] != streams {
		t.Fatalf("completed section was scanned again: %v", resolver.calls)
	}
	now = now.Add(16 * time.Minute)
	_ = mustObserverScan(t, &observer)
	if len(resolver.calls) != 3 {
		t.Fatalf("backfill repeated on the next scan: %v", resolver.calls)
	}
	addObserverBackfillSection(t, reopened, channel.ID, "shorts", now)
	if report := mustObserverScan(t, &observer); report.Queued != 1 || len(resolver.calls) != 4 || resolver.calls[3] != shorts {
		t.Fatalf("new section was not backfilled: report=%+v calls=%v", report, resolver.calls)
	}
	now = now.Add(25 * time.Hour)
	_ = mustObserverScan(t, &observer)
	if len(resolver.calls) != 7 || len(mustObserverJobs(t, reopened)) != 3 {
		t.Fatalf("periodic refresh or deduplication failed: calls=%v", resolver.calls)
	}
}

func reopenObserverStore(t *testing.T, store *sqlstore.Store, path string, now func() time.Time) *sqlstore.Store {
	t.Helper()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(now))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	return reopened
}

func addObserverBackfillSection(t *testing.T, store *sqlstore.Store, id, section string, now time.Time) {
	t.Helper()
	channel := mustObserverChannel(t, store, id)
	channel.Options.Sections = append(channel.Options.Sections, section)
	channel.NextCheck = now
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
}

func TestObserverFallsBackWhenFeedIsUnsupported(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	url := "https://example.test/video"
	resolver := &fakeResolver{
		entries: map[string][]ports.Entry{channel.URL + "/videos": {{ID: "one", Extractor: "youtube", URL: url}}},
		infos:   map[string]domain.Info{url: {ID: "one", Extractor: "youtube", WebpageURL: url, Availability: "public"}},
	}
	observer := Observer{
		Channels: store, Jobs: store, Feed: failingChannelFeed{err: domain.ErrUnsupportedURL},
		Resolver: resolver, Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now: func() time.Time { return now },
	}
	if report := mustObserverScan(t, &observer); report.Queued != 1 {
		t.Fatalf("unsupported feed did not fall back to sections: %+v", report)
	}
}

func TestObserverWithoutFeedKeepsScanningSections(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	channel.Options.Backfill = true
	channel.Options.Sections = []string{"videos"}
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	section := channel.URL + "/videos"
	first, second := "https://example.test/one", "https://example.test/two"
	resolver := &trackingBackfillResolver{fakeResolver: &fakeResolver{
		entries: map[string][]ports.Entry{section: {{ID: "one", Extractor: "youtube", URL: first}}},
		infos: map[string]domain.Info{
			first:  {ID: "one", Extractor: "youtube", WebpageURL: first, Availability: "public"},
			second: {ID: "two", Extractor: "youtube", WebpageURL: second, Availability: "public"},
		},
	}}
	observer := Observer{
		Channels: store, Jobs: store, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	if report := mustObserverScan(t, &observer); report.Queued != 1 {
		t.Fatalf("first scan = %+v", report)
	}
	resolver.entries[section] = append(resolver.entries[section], ports.Entry{ID: "two", Extractor: "youtube", URL: second})
	now = now.Add(16 * time.Minute)
	if report := mustObserverScan(t, &observer); report.Queued != 1 || len(resolver.calls) != 2 {
		t.Fatalf("feedless source did not rescan: report=%+v calls=%v", report, resolver.calls)
	}
}

func TestObserverQueuesLiveJobWithChatPolicy(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	channel.Options.Chat = domain.ChatMessagesAndAvatars
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	url := "https://www.youtube.com/watch?v=live1"
	observer := Observer{
		Channels: store, Jobs: store,
		Feed: &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
			channel.ID: {Items: []ports.ChannelFeedItem{{
				ID: "live1", URL: url, PublishedAt: now,
			}}},
		}},
		Resolver: observerResolver(map[string]domain.Info{
			url: {ID: "live1", Extractor: "youtube", WebpageURL: url, LiveStatus: "is_live"},
		}),
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Now:     func() time.Time { return now },
	}
	report := mustObserverScan(t, &observer)
	requireObserverCounts(t, report, 1)
	jobs := mustObserverJobs(t, store)
	if jobs[0].Kind != domain.JobLive || jobs[0].Options.Chat != domain.ChatMessagesAndAvatars {
		t.Fatalf("live job = %+v", jobs[0])
	}
}

func TestObserverRunReportsErrorsAndStopsOnCancellation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	feedErr := errors.New("feed unavailable")
	observer := Observer{
		Channels: store, Jobs: store, Resolver: observerResolver(nil),
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Feed:    failingChannelFeed{err: feedErr},
		Now:     func() time.Time { return now },
	}
	ctx, cancel := context.WithCancel(t.Context())
	observer.OnErr = func(err error) {
		if !errors.Is(err, feedErr) {
			t.Errorf("observer error = %v", err)
		}
		cancel()
	}
	observer.Wait = func(ctx context.Context, _ time.Duration) error {
		<-ctx.Done()
		return ctx.Err()
	}
	if err := observer.Run(ctx, time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

type failingChannelFeed struct {
	err error
}

func (f failingChannelFeed) Fetch(
	context.Context,
	domain.Channel,
	string,
	string,
) (ports.ChannelFeedResult, error) {
	return ports.ChannelFeedResult{}, f.err
}

func TestObserverValidationAndScheduleErrors(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	valid := Observer{
		Channels: store, Jobs: store, Resolver: observerResolver(nil),
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
	}
	tests := []struct {
		name   string
		mutate func(*Observer)
	}{
		{name: "channels", mutate: func(observer *Observer) { observer.Channels = nil }},
		{name: "jobs", mutate: func(observer *Observer) { observer.Jobs = nil }},
		{name: "resolver", mutate: func(observer *Observer) { observer.Resolver = nil }},
		{name: "archive", mutate: func(observer *Observer) { observer.Archive = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			observer := valid
			tt.mutate(&observer)
			if _, err := observer.Scan(t.Context()); err == nil {
				t.Fatal("invalid observer succeeded")
			}
		})
	}
	for _, expression := range []string{"", "61 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "*/0 * * * *", "1-0 * * * *"} {
		if expression == "" {
			continue
		}
		if _, err := nextCron(time.Now(), expression); err == nil {
			t.Errorf("invalid cron %q accepted", expression)
		}
	}
	channel := observerChannel(time.Now())
	channel.Options.QuietStart = "25:00"
	channel.Options.QuietEnd = "12:00"
	if _, _, err := channelCheckTime(channel, time.Now()); err == nil {
		t.Fatal("invalid quiet time accepted")
	}
}

func TestObserverScheduleHelpers(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, time.December, 10, 23, 30, 0, 0, time.Local)
	channel := observerChannel(start)
	channel.Options.QuietStart = "23:00"
	channel.Options.QuietEnd = "01:00"
	quiet, until, err := channelCheckTime(channel, start)
	if err != nil || !quiet || until.Hour() != 1 {
		t.Fatalf("overnight quiet = %t %s %v", quiet, until, err)
	}
	cron, err := nextCron(time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local), "*/15 9-17 * * 1-5")
	if err != nil {
		t.Fatal(err)
	}
	if cron.Minute()%15 != 0 {
		t.Fatalf("cron = %s", cron)
	}
	unknown := domain.Info{RequestedFormats: []domain.Format{{Tbr: 0}}}
	if got := estimatedObserverBytes(unknown); got != 0 {
		t.Fatalf("unknown size = %d", got)
	}
	huge := domain.Info{Filesize: 1 << 62}
	if got := estimatedObserverBytes(huge); got != 1<<63-1 {
		t.Fatalf("huge size = %d", got)
	}
	limited := &domain.Channel{
		Options:         domain.ChannelOptions{DailyVideos: 1, DailyBytes: 100},
		DailyVideoCount: 1,
		DailyByteCount:  100,
	}
	if observerQuotaAvailable(limited, 1) {
		t.Fatal("exhausted quota accepted")
	}
}

func observerChannel(now time.Time) domain.Channel {
	return domain.Channel{
		ID:         "UC0000000000000000000001",
		URL:        "https://www.youtube.com/channel/UC0000000000000000000001",
		Collection: "preservation",
		Auto:       true,
		NextCheck:  now,
		Options: domain.ChannelOptions{
			Sections: []string{"videos", "streams"},
			Interval: 15 * time.Minute,
		},
	}
}

func observerResolver(infos map[string]domain.Info) *fakeResolver {
	return &fakeResolver{infos: infos}
}

func openObserverStore(t *testing.T, now func() time.Time) (*sqlstore.Store, string) {
	t.Helper()
	path := t.TempDir() + "/jobs.sqlite"
	store, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(now))
	if err != nil {
		t.Fatal(err)
	}
	return store, path
}

func mustObserverScan(t *testing.T, observer *Observer) ObserverReport {
	t.Helper()
	report, err := observer.Scan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func mustObserverChannel(t *testing.T, store ports.ChannelStore, id string) domain.Channel {
	t.Helper()
	channel, err := store.GetChannel(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return channel
}

func mustObserverJobs(t *testing.T, store ports.JobStore) []domain.Job {
	t.Helper()
	jobs, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{})
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func requireObserverCounts(t *testing.T, report ObserverReport, queued int) {
	t.Helper()
	if report.Checked != 1 || report.Queued != queued || report.Skipped != 0 {
		t.Fatalf("report = %+v, want checked %d queued %d skipped %d",
			report, 1, queued, 0)
	}
}

func requireObserverJob(t *testing.T, jobs []domain.Job, collection string, earliest time.Time) {
	t.Helper()
	if len(jobs) != 1 || jobs[0].Options.Collection != collection ||
		!jobs[0].NotBefore.IsZero() && jobs[0].NotBefore.Before(earliest) {
		t.Fatalf("jobs = %+v", jobs)
	}
}
