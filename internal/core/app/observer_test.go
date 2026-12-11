package app

import (
	"context"
	"errors"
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
