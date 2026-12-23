package app

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestChannelManagerResolvesHandlesAndDefaults(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	handleURL := "https://www.youtube.com/@invented"
	firstURL := "https://www.youtube.com/watch?v=one"
	resolver := &fakeResolver{
		entries: map[string][]ports.Entry{
			handleURL + "/videos": {{ID: "one", Extractor: "youtube", URL: firstURL}},
		},
		infos: map[string]domain.Info{
			firstURL: {
				ID: "one", Extractor: "youtube", WebpageURL: firstURL,
				ChannelID: "UC0000000000000000000001",
			},
		},
	}
	manager := ChannelManager{
		Channels: store, Resolver: resolver, Now: func() time.Time { return now },
	}
	channel, err := manager.Add(t.Context(), ChannelAdd{
		URL: handleURL, Collection: "preservation", Auto: true, UserID: 7, ChatID: 9,
	})
	if err != nil {
		t.Fatal(err)
	}
	if channel.ID != "UC0000000000000000000001" ||
		channel.URL != "https://www.youtube.com/channel/"+channel.ID ||
		channel.Collection != "preservation" || channel.UserID != 7 ||
		channel.Options.Interval != 15*time.Minute ||
		len(channel.Options.Sections) != 3 || channel.NextCheck != now {
		t.Fatalf("channel = %+v", channel)
	}
}

func TestChannelManagerAddDoesNotTakeOverWatchedChannel(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	manager := ChannelManager{Channels: store, Resolver: &fakeResolver{}, Now: func() time.Time { return now }}
	add := ChannelAdd{
		URL: "https://www.youtube.com/channel/UC0000000000000000000001", Collection: "admin_coll",
		Auto: true, UserID: 1, ChatID: 1, Options: domain.ChannelOptions{DailyVideos: 1, Delay: 6 * time.Hour},
	}
	watched, err := manager.Add(t.Context(), add)
	if err != nil {
		t.Fatal(err)
	}
	scanned := watched
	scanned.FeedETag, scanned.DailyVideoCount = `"etag"`, 1
	if err := store.UpdateChannelScan(t.Context(), scanned, watched.NextCheck); err != nil {
		t.Fatal(err)
	}
	if err := manager.Pause(t.Context(), watched.ID); err != nil {
		t.Fatal(err)
	}
	before := mustObserverChannel(t, store, watched.ID)

	now = now.Add(time.Hour)
	add.Collection, add.UserID, add.ChatID, add.Options = "user_coll", 2, 2, domain.ChannelOptions{}
	existing, err := manager.Add(t.Context(), add)
	if !errors.Is(err, ports.ErrChannelExists) || existing.ID != watched.ID || existing.UserID != 1 {
		t.Fatalf("second add = %+v, %v", existing, err)
	}
	if after := mustObserverChannel(t, store, watched.ID); !reflect.DeepEqual(after, before) {
		t.Fatalf("adding again changed the channel:\n%+v\n%+v", before, after)
	}
}

func TestChannelManagerUsesTheSectionOfTheLink(t *testing.T) {
	t.Parallel()

	const link = "https://www.youtube.com/channel/UC0000000000000000000001/streams"
	for name, tt := range map[string]struct {
		url    string
		chosen []string
		want   []string
	}{
		"link section":    {url: link, want: []string{"streams"}},
		"chosen sections": {url: link, chosen: []string{"videos"}, want: []string{"videos"}},
		"whole channel": {
			url: strings.TrimSuffix(link, "/streams"), want: []string{"videos", "shorts", "streams"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			manager := ChannelManager{Channels: openDispatchStore(t, time.Now)}
			channel, err := manager.Add(t.Context(), ChannelAdd{
				URL: tt.url, Collection: "preservation", Options: domain.ChannelOptions{Sections: tt.chosen},
			})
			if err != nil || !reflect.DeepEqual(channel.Options.Sections, tt.want) {
				t.Fatalf("sections = %v, %v; want %v", channel.Options.Sections, err, tt.want)
			}
		})
	}
}

func TestChannelManagerFindsTheRequestedChannel(t *testing.T) {
	t.Parallel()

	const (
		right, wrong = "UC0000000000000000000001", "UC0000000000000000000002"
		channelURL   = "https://www.youtube.com/@Right"
	)
	video := func(id string) string { return "https://www.youtube.com/watch?v=" + id }
	by := func(channel, handle string) domain.Info {
		return domain.Info{ChannelID: channel, UploaderURL: "https://www.youtube.com/@" + handle}
	}
	for name, tt := range map[string]struct {
		link     string
		sections map[string][]string
		missing  []string
		infos    map[string]domain.Info
		failing  map[string]error
		want     string
		wantErr  error
	}{
		"joint upload of another channel comes first": {
			sections: map[string][]string{"videos": {"one", "two"}},
			infos:    map[string]domain.Info{"one": by(wrong, "other"), "two": by(right, "right")},
			want:     right,
		},
		"scheduled premiere comes first": {
			sections: map[string][]string{"videos": {"one", "two"}},
			infos:    map[string]domain.Info{"two": by(right, "right")},
			failing:  map[string]error{"one": domain.ErrUnavailable},
			want:     right,
		},
		"channel without a videos tab": {
			sections: map[string][]string{"shorts": {"one"}}, missing: []string{"videos"},
			infos: map[string]domain.Info{"one": by(right, "right")},
			want:  right,
		},
		"renamed channel": {
			sections: map[string][]string{"videos": {"one", "two"}},
			infos:    map[string]domain.Info{"one": by(right, "new"), "two": by(right, "new")},
			want:     right,
		},
		"legacy name cannot be compared": {
			link:     "https://www.youtube.com/c/Right",
			sections: map[string][]string{"videos": {"one"}},
			infos:    map[string]domain.Info{"one": by(right, "whatever")},
			want:     right,
		},
		"only videos of another channel": {
			sections: map[string][]string{"videos": {"one"}, "playlists": {"two"}},
			infos:    map[string]domain.Info{"one": by(wrong, "other"), "two": by(wrong, "right")},
			wantErr:  domain.ErrInvalidInfo,
		},
		"bot check ends the lookup": {
			sections: map[string][]string{"videos": {"one", "two"}},
			infos:    map[string]domain.Info{"two": by(right, "right")},
			failing:  map[string]error{"one": domain.ErrBotCheck},
			wantErr:  domain.ErrBotCheck,
		},
	} {
		t.Run(name, func(t *testing.T) {
			link := tt.link
			if link == "" {
				link = channelURL
			}
			resolver := &sectionResolver{failing: map[string]error{}, fakeResolver: &fakeResolver{
				entries: map[string][]ports.Entry{}, infos: map[string]domain.Info{}, probeErr: map[string]error{},
			}}
			for section, ids := range tt.sections {
				for _, id := range ids {
					resolver.entries[link+"/"+section] = append(resolver.entries[link+"/"+section],
						ports.Entry{ID: id, Extractor: "youtube", URL: video(id)})
				}
			}
			for _, section := range tt.missing {
				resolver.failing[link+"/"+section] = domain.ErrSectionMissing
			}
			for id, info := range tt.infos {
				resolver.infos[video(id)] = info
			}
			for id, err := range tt.failing {
				resolver.probeErr[video(id)] = err
			}
			manager := ChannelManager{Channels: openDispatchStore(t, time.Now), Resolver: resolver}
			channel, err := manager.Add(t.Context(), ChannelAdd{
				URL: link, Collection: "preservation", Options: domain.ChannelOptions{Sections: []string{"playlists"}},
			})
			if channel.ID != tt.want || !errors.Is(err, tt.wantErr) {
				t.Fatalf("channel = %q, %v; want %q, %v", channel.ID, err, tt.want, tt.wantErr)
			}
			if len(resolver.probed) > maxIdentityProbes {
				t.Errorf("%d videos were probed", len(resolver.probed))
			}
		})
	}
}

// sectionResolver fails for chosen listings and records all of them.
type sectionResolver struct {
	*fakeResolver
	failing map[string]error
	listed  []string
}

func (r *sectionResolver) Entries(ctx context.Context, url string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	r.listed = append(r.listed, url)
	if err := r.failing[url]; err != nil {
		return nil, err
	}
	return r.fakeResolver.Entries(ctx, url, fetch)
}

func TestChannelManagerAppliesANewScheduleAtOnce(t *testing.T) {
	t.Parallel()

	checked := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	now := checked.Add(10 * time.Minute)
	monthly := domain.ChannelOptions{Cron: "0 0 1 * *"}
	for name, tt := range map[string]struct {
		from, to domain.ChannelOptions
		want     time.Time
	}{
		"shorter interval":  {monthly, domain.ChannelOptions{Interval: time.Hour}, checked.Add(time.Hour)},
		"overdue interval":  {monthly, domain.ChannelOptions{Interval: 5 * time.Minute}, now},
		"other cron":        {monthly, domain.ChannelOptions{Cron: "0 18 * * *"}, checked.Add(6 * time.Hour)},
		"quiet hours ended": {withQuiet(monthly), monthly, time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)},
		"other setting":     {monthly, domain.ChannelOptions{Cron: monthly.Cron, DailyVideos: 3}, checked.Add(720 * time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			store := openDispatchStore(t, func() time.Time { return now })
			channel := observerChannel(checked)
			channel.Options = tt.from
			channel.LastChecked, channel.NextCheck = checked, checked.Add(720*time.Hour)
			if err := store.UpsertChannel(t.Context(), channel); err != nil {
				t.Fatal(err)
			}
			manager := ChannelManager{Channels: store, Now: func() time.Time { return now }}
			channel.Options = tt.to
			if err := manager.Update(t.Context(), channel); err != nil {
				t.Fatal(err)
			}
			if got := mustObserverChannel(t, store, channel.ID).NextCheck; !got.Equal(tt.want) {
				t.Fatalf("next check = %s, want %s", got, tt.want)
			}
		})
	}
}

func withQuiet(options domain.ChannelOptions) domain.ChannelOptions {
	options.QuietStart, options.QuietEnd = "22:00", "06:00"
	return options
}

func TestShortestCheckInterval(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		interval time.Duration
		cron     string
		want     time.Duration
	}{
		{0, "", 0},
		{time.Nanosecond, "", time.Nanosecond},
		{0, "* * * * *", time.Minute},
		{0, "0 * * * *", time.Hour},
		{0, "*/5 * * * *", 5 * time.Minute},
		{0, "58,1 * * * *", 3 * time.Minute},
		{0, "10,12 3 * * *", 2 * time.Minute},
	} {
		got, err := ShortestCheckInterval(domain.ChannelOptions{Interval: tt.interval, Cron: tt.cron})
		if err != nil || got != tt.want {
			t.Errorf("%s %q = %s, %v; want %s", tt.interval, tt.cron, got, err, tt.want)
		}
	}
	if _, err := ShortestCheckInterval(domain.ChannelOptions{Cron: "0"}); !errors.Is(err, ErrInvalidChannelPolicy) {
		t.Errorf("invalid cron = %v", err)
	}
}

func TestChannelManagerCountsVideoStates(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	channel := observerChannel(time.Now())
	if err := store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	for id, state := range map[string]string{
		"a": "public", "b": ports.ObservationPending, "c": ports.ObservationUpcoming, "d": ports.ObservationLive,
		"e": ports.ObservationPostLive, "f": "subscriber_only", "g": ports.ObservationUnavailable, "h": "private",
	} {
		if _, err := store.UpsertObservation(t.Context(), domain.ChannelObservation{
			ChannelID: channel.ID, VideoID: id, URL: "https://example.test/" + id, Availability: state,
		}); err != nil {
			t.Fatal(err)
		}
	}
	manager := ChannelManager{Channels: store}
	states, err := manager.VideoStates(t.Context(), channel.ID)
	if want := (ChannelVideoStates{Waiting: 1, Streams: 3, Members: 1, Unavailable: 2}); err != nil || states != want {
		t.Fatalf("states = %+v, %v; want %+v", states, err, want)
	}
}

func TestChannelManagerStableOtherSiteID(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	manager := ChannelManager{Channels: store, Resolver: &fakeResolver{}, Now: func() time.Time { return now }}
	first, err := manager.Add(t.Context(), ChannelAdd{
		URL: "https://example.test/channel", Collection: "preservation", Auto: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := manager.Add(t.Context(), ChannelAdd{
		URL: "https://example.test/channel", Collection: "preservation", Auto: true,
	})
	if !errors.Is(err, ports.ErrChannelExists) {
		t.Fatal(err)
	}
	if first.ID != second.ID || !strings.HasPrefix(first.ID, "site-") {
		t.Fatalf("stable IDs = %q %q", first.ID, second.ID)
	}
}

func TestChannelManagerLifecycle(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	manager := ChannelManager{Channels: store, Resolver: &fakeResolver{}, Now: func() time.Time { return now }}
	first, err := manager.Add(t.Context(), ChannelAdd{
		URL: "https://example.test/channel", Collection: "preservation", Auto: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Pause(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	paused, err := manager.Get(t.Context(), first.ID)
	if err != nil || !paused.Paused {
		t.Fatalf("paused = %+v %v", paused, err)
	}
	if err := manager.Resume(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	paused, err = manager.Get(t.Context(), first.ID)
	if err != nil || paused.Paused {
		t.Fatalf("resumed = %+v %v", paused, err)
	}
	channels, err := manager.List(t.Context(), domain.ChannelFilter{}, domain.ChannelPage{})
	if err != nil || len(channels) != 1 {
		t.Fatalf("channels = %+v %v", channels, err)
	}
	paused.Collection = "science"
	if err := manager.Update(t.Context(), paused); err != nil {
		t.Fatal(err)
	}
	updated, err := manager.Get(t.Context(), first.ID)
	if err != nil || updated.Collection != "science" {
		t.Fatalf("updated = %+v %v", updated, err)
	}
	if err := manager.Remove(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Get(t.Context(), first.ID); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Fatalf("removed = %v", err)
	}
}

func TestChannelManagerRejectsInvalidPolicy(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	manager := ChannelManager{Channels: store, Resolver: &fakeResolver{}}
	tests := []ChannelAdd{
		{URL: "https://example.test/channel"},
		{
			URL: "https://example.test/channel", Collection: "bad collection",
		},
		{
			URL: "https://example.test/channel", Collection: "preservation",
			Options: domain.ChannelOptions{Sections: []string{"unknown"}},
		},
		{
			URL: "https://example.test/channel", Collection: "preservation",
			Options: domain.ChannelOptions{Interval: time.Minute, Cron: "0 * * * *"},
		},
		{
			URL: "https://example.test/channel", Collection: "preservation",
			Options: domain.ChannelOptions{Chat: "everything"},
		},
		{
			URL: "https://example.test/channel", Collection: "preservation",
			Options: domain.ChannelOptions{Interval: -time.Minute},
		},
		{
			URL: "https://example.test/channel", Collection: "preservation",
			Options: domain.ChannelOptions{Delay: -time.Minute},
		},
		{
			URL: "https://example.test/channel", Collection: "preservation",
			Options: domain.ChannelOptions{DailyVideos: -1},
		},
		{
			URL: "https://example.test/channel", Collection: "preservation",
			Options: domain.ChannelOptions{Cron: "invalid"},
		},
		{
			URL: "https://example.test/channel", Collection: "preservation",
			Options: domain.ChannelOptions{QuietStart: "22:00"},
		},
		{
			URL: "https://example.test/channel", Collection: "preservation",
			Options: domain.ChannelOptions{QuietStart: "22:00", QuietEnd: "22:00"},
		},
		{
			URL: "https://example.test/channel", Collection: "preservation",
			Options: domain.ChannelOptions{QuietStart: "6:00", QuietEnd: "06:00"},
		},
	}
	for i, input := range tests {
		if _, err := manager.Add(t.Context(), input); !errors.Is(err, ErrInvalidChannelPolicy) {
			t.Errorf("invalid input %d = %v: %+v", i, err, input)
		}
	}
	nilManager := ChannelManager{}
	if _, err := nilManager.Add(t.Context(), ChannelAdd{}); err == nil {
		t.Fatal("manager without store succeeded")
	}
	if err := manager.Pause(t.Context(), "missing"); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Fatalf("pause missing = %v", err)
	}
}

func TestChannelManagerReservesOneLookupAtATime(t *testing.T) {
	t.Parallel()

	manager := &ChannelManager{}
	release, err := manager.ReserveLookup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := manager.ReserveLookup(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("second reservation = %v", err)
	}
	release()
	if release, err = manager.ReserveLookup(t.Context()); err != nil {
		t.Fatalf("reservation after the release = %v", err)
	}
	release()
}

func TestChannelManagerSurfacesLedgerFailures(t *testing.T) {
	t.Parallel()

	failure := errors.New("disk full")
	for _, method := range []string{"get", "open", "add"} {
		t.Run(method, func(t *testing.T) {
			h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.DailyBytes = 1 })
			if _, err := h.store.UpsertObservation(t.Context(), domain.ChannelObservation{
				ChannelID: h.channel.ID, VideoID: "large", URL: "large", Availability: ports.ObservationOverLimit,
			}); err != nil {
				t.Fatal(err)
			}
			manager := ChannelManager{Channels: &brokenStore{ChannelStore: h.store, fails: method, err: failure}}
			_, countErr := manager.VideoStates(t.Context(), h.channel.ID)
			if errors.Is(countErr, failure) != (method != "add") {
				t.Errorf("video states = %v", countErr)
			}
			h.channel.Options.DailyBytes = 0
			if err := manager.Update(t.Context(), h.channel); !errors.Is(err, failure) {
				t.Errorf("raised limit = %v", err)
			}
		})
	}
	// Removed between listing the channels and counting its videos.
	h := newObserverHarness(t, nil)
	manager := ChannelManager{Channels: &removedChannel{h.store}}
	if states, err := manager.VideoStates(t.Context(), h.channel.ID); err != nil || states != (ChannelVideoStates{}) {
		t.Errorf("states of a removed channel = %+v, %v", states, err)
	}
}

type removedChannel struct{ ports.ChannelStore }

func (removedChannel) CountObservations(context.Context, string) (map[string]int, error) {
	return map[string]int{ports.ObservationPending: 1}, nil
}

func (removedChannel) GetChannel(context.Context, string) (domain.Channel, error) {
	return domain.Channel{}, domain.ErrChannelNotFound
}
