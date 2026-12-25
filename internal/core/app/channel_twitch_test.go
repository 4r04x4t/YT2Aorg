package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestAddTwitchChannel(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, link string
		sections   []string
		want       []string
	}{
		{name: "channel", link: "https://www.twitch.tv/ExampleStreamer", want: []string{"broadcasts"}},
		{name: "the link of its past broadcasts", link: watchedArchives, want: []string{"broadcasts"}},
		{name: "all its videos", link: watchedTwitch + "/videos", want: []string{"broadcasts"}},
		{name: "what runs now", link: "twitch.tv/examplestreamer/live", want: []string{"broadcasts"}},
		{name: "one of its streams", link: directURL("316341660369"), want: []string{"broadcasts"}},
		{name: "its clips", link: watchedTwitch + "/clips?filter=clips&range=7d", want: []string{"clips"}},
		{name: "options before the link", link: watchedTwitch + "/clips", sections: []string{"highlights", "vods", "archives"},
			want: []string{"highlights", "broadcasts"}},
		{name: "everything", link: watchedTwitch, sections: []string{"all"}, want: []string{"broadcasts", "highlights", "uploads", "clips"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// Without a resolver every request would panic.
			manager := ChannelManager{Channels: openDispatchStore(t, time.Now)}
			channel, err := manager.Add(t.Context(), ChannelAdd{
				URL: tt.link, Collection: "x", Auto: true, Options: domain.ChannelOptions{Sections: tt.sections},
			})
			if err != nil {
				t.Fatal(err)
			}
			if channel.ID != "twitch-examplestreamer" || channel.URL != watchedTwitch || !slices.Equal(channel.Options.Sections, tt.want) {
				t.Errorf("channel = %s, %s with %v; want %v", channel.ID, channel.URL, channel.Options.Sections, tt.want)
			}
			if channel.Options.Interval != defaultChannelInterval {
				t.Errorf("interval = %s", channel.Options.Interval)
			}
		})
	}
}

func TestTwitchChannelRefusesUnknownSections(t *testing.T) {
	t.Parallel()

	manager := ChannelManager{Channels: openDispatchStore(t, time.Now)}
	wantRefused := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrInvalidChannelPolicy) || !errors.Is(err, ErrTwitchSection) ||
			!strings.Contains(err.Error(), "broadcasts, highlights, uploads, clips") {
			t.Errorf("error = %v, want one that names the sections", err)
		}
	}
	add := ChannelAdd{URL: watchedTwitch, Collection: "x"}
	for _, section := range []string{"videos", "shorts", "live", ""} {
		add.Options.Sections = []string{"clips", section}
		_, err := manager.Add(t.Context(), add)
		wantRefused(err)
	}
	add.Options.Sections = nil
	channel, err := manager.Add(t.Context(), add)
	if err != nil {
		t.Fatal(err)
	}
	channel.Options.Sections = []string{"videos"}
	wantRefused(manager.Update(t.Context(), channel))
	channel.Options.Sections = []string{"uploads"}
	if err := manager.Update(t.Context(), channel); err != nil {
		t.Errorf("a section of Twitch = %v", err)
	}
	add.Collection = ""
	if _, err := manager.Add(t.Context(), add); !errors.Is(err, ErrInvalidChannelPolicy) {
		t.Errorf("no collection = %v", err)
	}
}

// Single videos and collections of Twitch are sources like those of other sites.
func TestOtherTwitchLinksAreNoChannels(t *testing.T) {
	t.Parallel()

	manager := ChannelManager{Channels: openDispatchStore(t, time.Now)}
	for _, link := range []string{"https://www.twitch.tv/collections/Invented1", broadcastURL(1)} {
		channel, err := manager.Add(context.Background(), ChannelAdd{URL: link, Collection: "x"})
		if err != nil || !strings.HasPrefix(channel.ID, "site-") {
			t.Errorf("%s: %+v, %v", link, channel, err)
		}
		if _, ok := TwitchLogin(channel); ok {
			t.Errorf("%s counts as a channel", link)
		}
	}
}

// A channel need not have every section. An empty one is no failure when another
// has something.
func TestEmptyTwitchSectionsAreNoFailure(t *testing.T) {
	t.Parallel()

	uploads := links.TwitchSectionURL(watchedLogin, links.TwitchUploads)
	for name, tt := range map[string]struct {
		entries []ports.Entry
		want    Status
	}{
		"the others have videos": {[]ports.Entry{listedBroadcast(1, "900001", time.Now().Add(-48*time.Hour))}, StatusSkipped},
		"nothing at all":         {nil, StatusFailed},
	} {
		e := newEnv()
		e.resolver.entries[watchedTwitch] = tt.entries
		e.resolver.infos[broadcastURL(1)] = pastBroadcast(1, "900001", time.Now().Add(-48*time.Hour))
		report, err := e.archiver(t).ArchiveMany(t.Context(), []string{watchedTwitch, uploads}, Options{Collection: "x", DryRun: true})
		if err != nil {
			t.Fatal(err)
		}
		if last := report.Results[len(report.Results)-1]; last.URL != uploads || last.Status != tt.want || !errors.Is(last.Err, ErrNoVideos) {
			t.Errorf("%s: %+v, want %s", name, last, tt.want)
		}
	}
}
