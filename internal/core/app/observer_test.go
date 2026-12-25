package app

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type fakeChannelFeed struct {
	feeds       map[string]ports.ChannelFeedResult
	etag        string
	mod         string
	calls       int
	conditional bool
}

func (f *fakeChannelFeed) Fetch(
	_ context.Context,
	channel domain.Channel,
	etag, modified string,
) (ports.ChannelFeedResult, error) {
	f.calls++
	f.etag = etag
	f.mod = modified
	result := f.feeds[channel.ID]
	if f.conditional && etag != "" && etag == result.ETag {
		return ports.ChannelFeedResult{ETag: result.ETag, LastModified: result.LastModified, NotModified: true}, nil
	}
	return result, nil
}

// The feed is forgotten once its videos are in the ledger, so an unfinished one
// must survive a feed that no longer lists it.
func TestObserverKeepsUnfinishedFeedItemsInTheLedger(t *testing.T) {
	for _, mode := range []string{"probe failure", "daily quota"} {
		t.Run(mode, func(t *testing.T) {
			now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
			store := openDispatchStore(t, func() time.Time { return now })
			channel := observerChannel(now)
			channel.FeedETag, channel.FeedLastModified = `"old"`, "old-date"
			if mode == "daily quota" {
				channel.Options.DailyVideos = 1
			}
			if err := store.UpsertChannel(t.Context(), channel); err != nil {
				t.Fatal(err)
			}
			const first = "https://www.youtube.com/watch?v=video000001"
			const second = "https://www.youtube.com/watch?v=video000002"
			feed := &fakeChannelFeed{conditional: true, feeds: map[string]ports.ChannelFeedResult{
				channel.ID: {
					ETag: `"new"`, LastModified: "new-date",
					Items: []ports.ChannelFeedItem{{ID: "video000001", URL: first}, {ID: "video000002", URL: second}},
				},
			}}
			resolver := observerResolver(map[string]domain.Info{
				first:  {ID: "video000001", Extractor: "youtube", WebpageURL: first, Availability: "public"},
				second: {ID: "video000002", Extractor: "youtube", WebpageURL: second, Availability: "public"},
			})
			if mode == "probe failure" {
				resolver.probeErr = map[string]error{second: errors.New("temporary probe failure")}
			}
			observer := Observer{
				Channels: store, Jobs: store, Feed: feed, Resolver: resolver,
				Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
				Now: func() time.Time { return now },
			}
			report, err := observer.Scan(t.Context())
			if (err != nil) != (mode == "probe failure") || report.Queued != 1 {
				t.Fatalf("first scan = %+v, %v", report, err)
			}
			stored := mustObserverChannel(t, store, channel.ID)
			if stored.FeedETag != `"new"` || stored.FeedLastModified != "new-date" {
				t.Fatalf("one unfinished video held back the validators: %+v", stored)
			}
			requireObserverPending(t, store, channel.ID, "video000002")
			now = now.Add(24 * time.Hour)
			resolver.probeErr = nil
			report = mustObserverScan(t, &observer)
			if report.Queued != 1 || len(mustObserverJobs(t, store)) != 2 {
				t.Fatalf("retry scan = %+v", report)
			}
			if feed.etag != `"new"` || feed.mod != "new-date" {
				t.Fatalf("second request sent validators %q, %q", feed.etag, feed.mod)
			}
		})
	}
}

func TestObserverBotCheckPausesSiteAcrossChannelsAndRestarts(t *testing.T) {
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
	const one = "https://www.youtube.com/watch?v=video000001"
	const two = "https://www.youtube.com/watch?v=video000002"
	feed := &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
		first.ID:  {ETag: `"new"`, Items: []ports.ChannelFeedItem{{ID: "video000001"}, {ID: "video000002"}}},
		second.ID: {Items: []ports.ChannelFeedItem{{ID: "video000002"}}},
	}}
	resolver := observerResolver(map[string]domain.Info{
		one: {ID: "video000001", Extractor: "youtube", WebpageURL: one, Availability: "public"},
		two: {ID: "video000002", Extractor: "youtube", WebpageURL: two, Availability: "public"},
	})
	resolver.probeErr = map[string]error{one: domain.ErrBotCheck}
	observer := Observer{
		Channels: store, Jobs: store, Feed: feed, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
		Now: func() time.Time { return now },
	}
	_, err := observer.Scan(t.Context())
	if !errors.Is(err, domain.ErrBotCheck) || len(resolver.probed) != 1 || feed.calls != 1 {
		t.Fatalf("bot-check scan: probes=%v feeds=%d err=%v", resolver.probed, feed.calls, err)
	}
	requireObserverPending(t, store, first.ID, "video000001", "video000002")
	until, ok, err := store.PausedUntil(t.Context(), "youtube.com")
	if err != nil || !ok || !until.Equal(now.Add(time.Hour)) {
		t.Fatalf("persisted cooldown = %s %t %v", until, ok, err)
	}
	observer.Cooldown = &SiteCooldown{}
	if _, err := observer.Scan(t.Context()); err != nil || feed.calls != 1 {
		t.Fatalf("restart ignored cooldown: feeds=%d err=%v", feed.calls, err)
	}
	now = until.Add(time.Second)
	resolver.probeErr = nil
	if _, err := observer.Scan(t.Context()); err != nil || len(resolver.probed) <= 1 {
		t.Fatalf("observer did not resume: probes=%v err=%v", resolver.probed, err)
	}
	if jobs := mustObserverJobs(t, store); len(jobs) != 2 {
		t.Fatalf("jobs after the pause = %+v", jobs)
	}
}

func TestObserverPersistsFeedBotCheckCooldown(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	observer := Observer{
		Channels: store, Jobs: store, Feed: failingChannelFeed{err: domain.ErrBotCheck},
		Resolver: observerResolver(nil), Archive: &fakeArchive{}, Archived: ArchivedVideos{Items: fakeItems{}},
		Now: func() time.Time { return now },
	}
	if _, err := observer.Scan(t.Context()); !errors.Is(err, domain.ErrBotCheck) {
		t.Fatalf("feed bot check = %v", err)
	}
	until, ok, err := store.PausedUntil(t.Context(), "youtube.com")
	if err != nil || !ok || !until.Equal(now.Add(time.Hour)) {
		t.Fatalf("feed cooldown = %s %t %v", until, ok, err)
	}
}

type failingObserverCooldownStore struct {
	ports.JobStore
	err    error
	until  time.Time
	writes *int
}

func (s failingObserverCooldownStore) PauseSite(context.Context, string, time.Time) error {
	if s.writes != nil {
		*s.writes++
	}
	return s.err
}

func (s failingObserverCooldownStore) PausedUntil(context.Context, string) (time.Time, bool, error) {
	return s.until, !s.until.IsZero(), nil
}

func TestObserverStopsWhenCooldownCannotBePersisted(t *testing.T) {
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
	feed := &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
		first.ID:  {Items: []ports.ChannelFeedItem{{ID: "video000001"}}},
		second.ID: {Items: []ports.ChannelFeedItem{{ID: "video000002"}}},
	}}
	resolver := observerResolver(nil)
	resolver.probeErr = map[string]error{"https://www.youtube.com/watch?v=video000001": domain.ErrBotCheck}
	storeErr := errors.New("cooldown store failed")
	observer := Observer{
		Channels: store, Jobs: failingObserverCooldownStore{JobStore: store, err: storeErr},
		Feed: feed, Resolver: resolver, Archive: &fakeArchive{}, Archived: ArchivedVideos{Items: fakeItems{}},
		Now: func() time.Time { return now },
	}
	_, err := observer.Scan(t.Context())
	if !errors.Is(err, domain.ErrBotCheck) || !errors.Is(err, storeErr) || feed.calls != 1 {
		t.Fatalf("scan after cooldown failure: feeds=%d err=%v", feed.calls, err)
	}
}

func TestObserverSkipsItemWhoseSiteIsCoolingDown(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	channel.ID, channel.URL = "generic-channel", "https://example.test/channel"
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	if err := store.PauseSite(t.Context(), "media.test", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	resolver := &fakeResolver{entries: map[string][]ports.Entry{
		channel.URL: {{ID: "video", Extractor: "generic", URL: "https://media.test/video"}},
	}}
	observer := Observer{
		Channels: store, Jobs: store, Resolver: resolver, Archive: &fakeArchive{}, Archived: ArchivedVideos{Items: fakeItems{}},
		Now: func() time.Time { return now },
	}
	report := mustObserverScan(t, &observer)
	if len(resolver.probed) != 0 || report.Skipped != 1 {
		t.Fatalf("cooled item was probed: probes=%v report=%+v", resolver.probed, report)
	}
}

func TestObserverReadingCooldownDoesNotRewriteIt(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	writes := 0
	observer := Observer{
		Jobs: failingObserverCooldownStore{
			JobStore: store, err: errors.New("read-only store"), until: now.Add(time.Hour), writes: &writes,
		},
		Now: func() time.Time { return now },
	}
	paused, err := observer.sitePaused(t.Context(), "https://youtube.com/watch?v=video000001")
	if err != nil || !paused || writes != 0 {
		t.Fatalf("read cooldown: paused=%t writes=%d err=%v", paused, writes, err)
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
				ID: "video000001", URL: "https://www.youtube.com/watch?v=video000001",
				Title: "New video", PublishedAt: now.Add(-2 * time.Hour),
			}},
		},
	}}
	resolver := observerResolver(map[string]domain.Info{
		"https://www.youtube.com/watch?v=video000001": {
			ID: "video000001", Extractor: "youtube",
			WebpageURL: "https://www.youtube.com/watch?v=video000001",
			Title:      "New video", Availability: "public", FilesizeApprox: 1_000,
		},
	})
	observer := Observer{
		Channels: store, Jobs: store, Feed: feed, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
		Fetch: domain.FetchOptions{Streams: domain.StreamsMux},
		Now:   func() time.Time { return now },
	}
	report := mustObserverScan(t, &observer)
	requireObserverCounts(t, report, 1, 1, 0)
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
	reopened, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(func() time.Time { return now }), sqlstore.WithoutFlush())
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
}

func TestYouTubeObserverDoesNotTrustItemOrProbeURLs(t *testing.T) {
	const id = "AbCdEf123_-"
	const canonical = "https://www.youtube.com/watch?v=" + id
	tests := []struct {
		name           string
		itemID         string
		probeID        string
		probeExtractor string
		wantErr        bool
		wantProbes     int
		wantQueued     int
	}{
		{"canonicalize URLs", id, id, "youtube", false, 1, 1},
		{"invalid item ID", "../escape", id, "youtube", true, 0, 0},
		{"URL used as ID", canonical, id, "youtube", true, 0, 0},
		{"whitespace in ID", " " + id, id, "youtube", true, 0, 0},
		{"mismatched probe ID", id, "OtherID1234", "youtube", true, 1, 0},
		{"mismatched extractor", id, id, "generic", true, 1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
			store := openDispatchStore(t, func() time.Time { return now })
			channel := observerChannel(now)
			if err := store.UpsertChannel(t.Context(), channel); err != nil {
				t.Fatal(err)
			}
			resolver := observerResolver(map[string]domain.Info{
				canonical: {ID: tt.probeID, Extractor: tt.probeExtractor, WebpageURL: "file:///etc/passwd"},
			})
			observer := Observer{
				Channels: store, Jobs: store,
				Feed: &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
					channel.ID: {Items: []ports.ChannelFeedItem{{ID: tt.itemID, URL: "http://169.254.169.254/"}}},
				}},
				Resolver: resolver, Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
				Now: func() time.Time { return now },
			}
			report, err := observer.Scan(t.Context())
			if (err != nil) != tt.wantErr || report.Queued != tt.wantQueued {
				t.Fatalf("report=%+v err=%v, want queued=%d error=%t", report, err, tt.wantQueued, tt.wantErr)
			}
			if len(resolver.probed) != tt.wantProbes {
				t.Fatalf("probed %q, want %d calls", resolver.probed, tt.wantProbes)
			}
			if tt.wantProbes > 0 && resolver.probed[0] != canonical {
				t.Errorf("probed %q, want %q", resolver.probed[0], canonical)
			}
			jobs := mustObserverJobs(t, store)
			if len(jobs) != tt.wantQueued || len(jobs) > 0 && jobs[0].URL != canonical {
				t.Errorf("jobs = %+v, want %d canonical jobs", jobs, tt.wantQueued)
			}
			if tt.wantQueued > 0 {
				observation, err := store.GetObservation(t.Context(), channel.ID, id)
				if err != nil || observation.URL != canonical {
					t.Errorf("observation = %+v err=%v, want canonical URL", observation, err)
				}
			}
		})
	}
}

func FuzzYouTubeObserverVideoID(f *testing.F) {
	for _, id := range []string{"AbCdEf123_-", "../escape", "https://example.test/", " AbCdEf123_-"} {
		f.Add(id)
	}
	f.Fuzz(func(t *testing.T, id string) {
		url, err := youtubeObservationURL("UC0000000000000000000001", id)
		if err != nil {
			return
		}
		if len(id) != 11 || strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") != "" ||
			url != "https://www.youtube.com/watch?v="+id {
			t.Fatalf("unsafe YouTube observation ID %q produced URL %q", id, url)
		}
	})
}

func TestGenericObserverKeepsNonYouTubeURLs(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	channel.ID, channel.URL = "generic-channel", "https://example.test/channel"
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	const videoURL = "https://example.test/video"
	resolver := &fakeResolver{
		entries: map[string][]ports.Entry{
			channel.URL: {{ID: "video", Extractor: "generic", URL: videoURL}},
		},
		infos: map[string]domain.Info{
			videoURL: {ID: "video", Extractor: "generic", WebpageURL: videoURL},
		},
	}
	observer := Observer{
		Channels: store, Jobs: store, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
		Now: func() time.Time { return now },
	}
	report := mustObserverScan(t, &observer)
	jobs := mustObserverJobs(t, store)
	if report.Queued != 1 || len(jobs) != 1 || jobs[0].URL != videoURL {
		t.Fatalf("report=%+v jobs=%+v", report, jobs)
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
		{ID: "video000001", URL: "https://www.youtube.com/watch?v=video000001", PublishedAt: now},
		{ID: "video000002", URL: "https://www.youtube.com/watch?v=video000002", PublishedAt: now},
	}
	feed := &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{channel.ID: {Items: feedItems}}}
	resolver := observerResolver(map[string]domain.Info{
		feedItems[0].URL: {ID: "video000001", Extractor: "youtube", WebpageURL: feedItems[0].URL, Availability: "public"},
		feedItems[1].URL: {ID: "video000002", Extractor: "youtube", WebpageURL: feedItems[1].URL, Availability: "public"},
	})
	observer := Observer{
		Channels: store, Jobs: store, Feed: feed, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
		Now: func() time.Time { return now },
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

func TestObserverDailyByteAccountingDoesNotOverflow(t *testing.T) {
	tests := []struct {
		name               string
		count, limit, size int64
		wantCount          int64
		wantQueued         int
		wantErr            bool
	}{
		{"limited overflow", math.MaxInt64 - 1, math.MaxInt64, 2, math.MaxInt64 - 1, 0, false},
		{"unrepresentable estimate", 0, math.MaxInt64, 1 << 62, 0, 0, true},
		{"unlimited overflow", math.MaxInt64 - 1, 0, 2, math.MaxInt64, 1, false},
		{"exact limit", 60, 100, 20, 100, 1, false},
		{"negative stored count", -1, 100, 1, -1, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
			store := openDispatchStore(t, func() time.Time { return now })
			channel := observerChannel(now)
			channel.Options.DailyBytes = tt.limit
			channel.DailyDate, channel.DailyByteCount = now.Format(time.DateOnly), tt.count
			if err := store.UpsertChannel(t.Context(), channel); err != nil {
				t.Fatal(err)
			}
			const videoURL = "https://www.youtube.com/watch?v=video000001"
			observer := Observer{
				Channels: store, Jobs: store,
				Feed: &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
					channel.ID: {Items: []ports.ChannelFeedItem{{ID: "video000001", URL: videoURL}}},
				}},
				Resolver: observerResolver(map[string]domain.Info{
					videoURL: {ID: "video000001", Extractor: "youtube", WebpageURL: videoURL, Filesize: tt.size},
				}),
				Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
				Now: func() time.Time { return now },
			}
			report, err := observer.Scan(t.Context())
			if (err != nil) != tt.wantErr || report.Queued != tt.wantQueued {
				t.Fatalf("report=%+v err=%v, want queued=%d error=%t", report, err, tt.wantQueued, tt.wantErr)
			}
			if got := mustObserverChannel(t, store, channel.ID).DailyByteCount; got != tt.wantCount {
				t.Errorf("daily bytes = %d, want %d", got, tt.wantCount)
			}
		})
	}
}

func TestObserverDefersUnknownSizeWhenChannelHasByteLimit(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	channel.Options.DailyBytes = 10_000
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	const url = "https://www.youtube.com/watch?v=video000001"
	feed := &fakeChannelFeed{conditional: true, feeds: map[string]ports.ChannelFeedResult{
		channel.ID: {ETag: `"new"`, Items: []ports.ChannelFeedItem{{ID: "video000001", URL: url}}},
	}}
	resolver := observerResolver(map[string]domain.Info{
		url: {ID: "video000001", Extractor: "youtube", WebpageURL: url, Availability: "public"},
	})
	observer := Observer{
		Channels: store, Jobs: store, Feed: feed, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
		Now: func() time.Time { return now },
	}
	report, err := observer.Scan(t.Context())
	if err == nil || !strings.Contains(err.Error(), "size estimate") || report.Queued != 0 ||
		len(mustObserverJobs(t, store)) != 0 {
		t.Fatalf("unknown-size scan = %+v, %v", report, err)
	}
	requireObserverPending(t, store, channel.ID, "video000001")
	now = now.Add(time.Hour)
	info := resolver.infos[url]
	info.FilesizeApprox = 1_000
	resolver.infos[url] = info
	report = mustObserverScan(t, &observer)
	if report.Queued != 1 || mustObserverChannel(t, store, channel.ID).DailyByteCount != 2_000 {
		t.Fatalf("known-size retry = %+v", report)
	}
}

func TestObserverAllowsUnknownSizeWithoutChannelByteLimit(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	channel := observerChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	const url = "https://www.youtube.com/watch?v=video000001"
	observer := Observer{
		Channels: store, Jobs: store,
		Feed: &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
			channel.ID: {Items: []ports.ChannelFeedItem{{ID: "video000001", URL: url}}},
		}},
		Resolver: observerResolver(map[string]domain.Info{
			url: {ID: "video000001", Extractor: "youtube", WebpageURL: url, Availability: "public"},
		}),
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
		Now: func() time.Time { return now },
	}
	if report := mustObserverScan(t, &observer); report.Queued != 1 {
		t.Fatalf("unlimited unknown-size scan = %+v", report)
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
	videoURL := "https://www.youtube.com/watch?v=member00001"
	_, err := store.UpsertObservation(t.Context(), domain.ChannelObservation{
		ChannelID: channel.ID, VideoID: "member00001", URL: videoURL,
		Availability: "public", PublishedAt: now.Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	feed := &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
		channel.ID: {Items: []ports.ChannelFeedItem{{
			ID: "member00001", URL: videoURL, PublishedAt: now.Add(-time.Hour),
		}}},
	}}
	resolver := observerResolver(map[string]domain.Info{
		videoURL: {
			ID: "member00001", Extractor: "youtube", WebpageURL: videoURL,
			Title: "Members video", Availability: "subscriber_only",
		},
	})
	observer := Observer{
		Channels: store, Jobs: store, Feed: feed, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
		Now: func() time.Time { return now },
	}
	if report := mustObserverScan(t, &observer); report.Skipped != 1 || len(resolver.probed) != 0 {
		t.Fatalf("a known video was probed again: %+v %v", report, resolver.probed)
	}
	now = now.Add(24 * time.Hour)
	report, err := observer.Scan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if report.Queued != 0 || report.Changes != 1 || report.Skipped == 0 {
		t.Fatalf("availability report = %+v", report)
	}
	observation, err := store.GetObservation(t.Context(), channel.ID, "member00001")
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
			ID: "member00001", URL: videoURL, PublishedAt: now.Add(-time.Hour),
		}}},
	}}
	observer.Archive = &fakeArchive{existing: map[string]domain.ExistingItem{
		"youtube-member00001": {
			Identifier: "youtube-member00001", URL: "https://archive.org/details/youtube-member00001", HasMedia: true,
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

func TestChannelQuietHoursAcrossMidnightAndDST(t *testing.T) {
	location, err := time.LoadLocation("Europe/Budapest")
	if err != nil {
		t.Skipf("time zone data unavailable: %v", err)
	}
	at := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2026, month, day, hour, minute, 0, 0, location)
	}
	fallFirst := time.Date(2026, time.October, 25, 0, 30, 0, 0, time.UTC).In(location)
	fallSecond := fallFirst.Add(time.Hour)
	tests := []struct {
		name  string
		now   time.Time
		until time.Time
	}{
		{"before end", at(time.December, 10, 5, 59), at(time.December, 10, 6, 0)},
		{"at end", at(time.December, 10, 6, 0), time.Time{}},
		{"midday", at(time.December, 10, 12, 0), time.Time{}},
		{"before start", at(time.December, 10, 21, 59), time.Time{}},
		{"at start", at(time.December, 10, 22, 0), at(time.December, 11, 6, 0)},
		{"after midnight", at(time.December, 11, 0, 0), at(time.December, 11, 6, 0)},
		{"spring evening", at(time.March, 28, 22, 0), at(time.March, 29, 6, 0)},
		{"spring before clock change", at(time.March, 29, 1, 59), at(time.March, 29, 6, 0)},
		{"spring after clock change", at(time.March, 29, 3, 0), at(time.March, 29, 6, 0)},
		{"fall evening", at(time.October, 24, 22, 0), at(time.October, 25, 6, 0)},
		{"fall first repeated hour", fallFirst, at(time.October, 25, 6, 0)},
		{"fall second repeated hour", fallSecond, at(time.October, 25, 6, 0)},
	}
	channel := domain.Channel{Options: domain.ChannelOptions{QuietStart: "22:00", QuietEnd: "06:00"}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			quiet, until, err := channelCheckTime(channel, tt.now)
			if err != nil || quiet != !tt.until.IsZero() || !until.Equal(tt.until) {
				t.Fatalf("quiet=%t until=%s err=%v, want quiet=%t until=%s",
					quiet, until, err, !tt.until.IsZero(), tt.until)
			}
		})
	}
}

func TestChannelQuietHoursAtDSTBoundaries(t *testing.T) {
	location, err := time.LoadLocation("Europe/Budapest")
	if err != nil {
		t.Skipf("time zone data unavailable: %v", err)
	}
	instant := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2026, month, day, hour, minute, 0, 0, time.UTC).In(location)
	}
	tests := []struct {
		name, start, end string
		now, until       time.Time
	}{
		{"missing end before jump", "22:00", "02:30", instant(time.March, 29, 0, 45), instant(time.March, 29, 1, 0)},
		{"first repeated end", "22:00", "02:30", instant(time.October, 25, 0, 15), instant(time.October, 25, 0, 30)},
		{"second repeated end", "22:00", "02:30", instant(time.October, 25, 1, 15), instant(time.October, 25, 1, 30)},
		{"clock rolls back before end", "02:30", "04:00", instant(time.October, 25, 0, 45), instant(time.October, 25, 1, 0)},
		{"second repeated start", "02:30", "04:00", instant(time.October, 25, 1, 45), instant(time.October, 25, 3, 0)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := domain.Channel{Options: domain.ChannelOptions{QuietStart: tt.start, QuietEnd: tt.end}}
			quiet, until, err := channelCheckTime(channel, tt.now)
			if err != nil || !quiet || !until.Equal(tt.until) {
				t.Fatalf("quiet=%t until=%s err=%v, want quiet until %s", quiet, until, err, tt.until)
			}
		})
	}
	channel := domain.Channel{Options: domain.ChannelOptions{QuietStart: "6:00", QuietEnd: "06:00"}}
	if _, _, err := channelCheckTime(channel, instant(time.March, 29, 0, 0)); err == nil {
		t.Fatal("equal quiet times accepted")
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
	oneURL := "https://www.youtube.com/watch?v=video000001"
	twoURL := "https://www.youtube.com/watch?v=video000002"
	resolver := &fakeResolver{
		entries: map[string][]ports.Entry{
			videoURL:  {{ID: "video000001", Extractor: "youtube", URL: "http://169.254.169.254/"}},
			streamURL: {{ID: "video000001", Extractor: "youtube", URL: oneURL}, {ID: "video000002", Extractor: "youtube", URL: twoURL}},
		},
		infos: map[string]domain.Info{
			oneURL: {ID: "video000001", Extractor: "youtube", WebpageURL: oneURL, Availability: "public"},
			twoURL: {ID: "video000002", Extractor: "youtube", WebpageURL: twoURL, Availability: "public"},
		},
	}
	observer := Observer{
		Channels: store, Jobs: store, Resolver: resolver,
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
		Now: func() time.Time { return now },
	}
	report := mustObserverScan(t, &observer)
	requireObserverCounts(t, report, 1, 2, 0)
	if jobs := mustObserverJobs(t, store); len(jobs) != 2 {
		t.Fatalf("backfill jobs = %+v", jobs)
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
	url := "https://www.youtube.com/watch?v=live0000001"
	observer := Observer{
		Channels: store, Jobs: store,
		Feed: &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
			channel.ID: {Items: []ports.ChannelFeedItem{{
				ID: "live0000001", URL: url, PublishedAt: now,
			}}},
		}},
		Resolver: observerResolver(map[string]domain.Info{
			url: {ID: "live0000001", Extractor: "youtube", WebpageURL: url, LiveStatus: "is_live"},
		}),
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
		Now: func() time.Time { return now },
	}
	report := mustObserverScan(t, &observer)
	requireObserverCounts(t, report, 1, 1, 0)
	jobs := mustObserverJobs(t, store)
	if jobs[0].Kind != domain.JobLive || jobs[0].Options.Chat != domain.ChatMessagesAndAvatars {
		t.Fatalf("live job = %+v", jobs[0])
	}
}

// A channel without own settings follows the server's; "off" is an own setting.
func TestObserverPassesExtrasOn(t *testing.T) {
	t.Parallel()

	server := domain.CommentOptions{Mode: domain.CommentsAll, Limit: 30}
	tests := map[string]struct {
		channel  domain.ChannelOptions
		comments domain.CommentOptions
		chat     domain.ChatMode
	}{
		"follows the server": {domain.ChannelOptions{}, server, domain.ChatMessages},
		"off": {domain.ChannelOptions{Chat: domain.ChatOff, Comments: domain.CommentOptions{Mode: domain.CommentsOff}},
			domain.CommentOptions{Mode: domain.CommentsOff, Limit: 30}, domain.ChatOff},
		"own": {domain.ChannelOptions{Chat: domain.ChatMessagesAndAvatars, Comments: domain.CommentOptions{Mode: domain.CommentsTop, Limit: 5}},
			domain.CommentOptions{Mode: domain.CommentsTop, Limit: 5}, domain.ChatMessagesAndAvatars},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
			store := openDispatchStore(t, func() time.Time { return now })
			channel := observerChannel(now)
			channel.Options.Chat, channel.Options.Comments = test.channel.Chat, test.channel.Comments
			if err := store.UpsertChannel(t.Context(), channel); err != nil {
				t.Fatal(err)
			}
			url := "https://www.youtube.com/watch?v=video000001"
			observer := Observer{
				Channels: store, Jobs: store, Comments: server, Chat: domain.ChatMessages,
				Feed: &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
					channel.ID: {Items: []ports.ChannelFeedItem{{ID: "video000001", URL: url, PublishedAt: now}}},
				}},
				Resolver: observerResolver(map[string]domain.Info{
					url: {ID: "video000001", Extractor: "youtube", WebpageURL: url, Availability: "public"},
				}),
				Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
				Now: func() time.Time { return now },
			}
			mustObserverScan(t, &observer)
			options := mustObserverJobs(t, store)[0].Options
			if options.Comments != test.comments || options.Chat != test.chat {
				t.Fatalf("job options = %+v", options)
			}
		})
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
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
		Feed: failingChannelFeed{err: feedErr},
		Now:  func() time.Time { return now },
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
		Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}},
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
	if got, err := estimatedObserverBytes(unknown); err != nil || got != 0 {
		t.Fatalf("unknown size = %d, err=%v", got, err)
	}
	huge := domain.Info{Filesize: 1 << 62}
	if _, err := estimatedObserverBytes(huge); !errors.Is(err, domain.ErrInvalidInfo) {
		t.Fatalf("huge size error = %v", err)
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
	store, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(now), sqlstore.WithoutFlush())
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

func requireObserverPending(t *testing.T, store ports.ChannelStore, channelID string, ids ...string) {
	t.Helper()
	for _, id := range ids {
		video, err := store.GetObservation(t.Context(), channelID, id)
		if err != nil || video.Availability != ports.ObservationPending {
			t.Fatalf("%s is no longer pending: %+v, %v", id, video, err)
		}
	}
}

func requireObserverCounts(t *testing.T, report ObserverReport, checked, queued, skipped int) {
	t.Helper()
	if report.Checked != checked || report.Queued != queued || report.Skipped != skipped {
		t.Fatalf("report = %+v, want checked %d queued %d skipped %d",
			report, checked, queued, skipped)
	}
}

func requireObserverJob(t *testing.T, jobs []domain.Job, collection string, earliest time.Time) {
	t.Helper()
	if len(jobs) != 1 || jobs[0].Options.Collection != collection ||
		!jobs[0].NotBefore.IsZero() && jobs[0].NotBefore.Before(earliest) {
		t.Fatalf("jobs = %+v", jobs)
	}
}
