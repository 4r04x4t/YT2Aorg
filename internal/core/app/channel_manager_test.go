package app

import (
	"errors"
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
	_, err = manager.Add(t.Context(), ChannelAdd{
		URL:        channel.URL,
		Collection: "science",
		Auto:       false,
		Options: domain.ChannelOptions{
			Sections: []string{"videos"},
			Interval: time.Hour,
			Chat:     domain.ChatMessages,
		},
	})
	if !errors.Is(err, domain.ErrChannelExists) {
		t.Fatalf("duplicate registration error = %v", err)
	}
	direct, err := manager.Get(t.Context(), channel.ID)
	if err != nil || direct.UserID != channel.UserID || direct.Collection != channel.Collection || !direct.Auto {
		t.Fatalf("duplicate altered channel = %+v, %v", direct, err)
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
	_, err = manager.Add(t.Context(), ChannelAdd{
		URL: "https://example.test/channel", Collection: "preservation", Auto: true,
	})
	if !errors.Is(err, domain.ErrChannelExists) {
		t.Fatalf("duplicate registration error = %v", err)
	}
	if !strings.HasPrefix(first.ID, "site-") {
		t.Fatalf("stable ID = %q", first.ID)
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

func TestChannelManagerRejectsStalePolicyUpdates(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	manager := ChannelManager{Channels: store, Resolver: &fakeResolver{}}
	channel, err := manager.Add(t.Context(), ChannelAdd{
		URL: "https://example.test/channel", Collection: "preservation", Auto: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Pause(t.Context(), channel.ID); err != nil {
		t.Fatal(err)
	}
	channel.Collection = "science"
	if err := manager.Update(t.Context(), channel); !errors.Is(err, domain.ErrChannelChanged) {
		t.Fatalf("stale policy update = %v", err)
	}
	current, err := manager.Get(t.Context(), channel.ID)
	if err != nil || !current.Paused || current.Collection != "preservation" {
		t.Fatalf("stale update changed policy: %+v, %v", current, err)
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
	}
	for i, input := range tests {
		if _, err := manager.Add(t.Context(), input); err == nil {
			t.Errorf("invalid input %d accepted: %+v", i, input)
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
