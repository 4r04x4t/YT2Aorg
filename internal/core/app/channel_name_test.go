package app

import (
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Several channels cannot be told apart by "UCaaaa…".
func TestNewChannelHasAName(t *testing.T) {
	t.Parallel()

	const page, video = "https://www.youtube.com/@invented", "https://www.youtube.com/watch?v=one"
	for name, test := range map[string]struct {
		info domain.Info
		want string
	}{
		"the name of the channel": {domain.Info{Channel: "Invented\u202e channel\n", Uploader: "x"}, "Invented channel"},
		"the name of the user":    {domain.Info{Uploader: "Somebody"}, "Somebody"},
		"only the handle":         {domain.Info{}, "@invented"},
	} {
		test.info.ID, test.info.WebpageURL, test.info.ChannelID = "one", video, deskChannel
		manager := &ChannelManager{Channels: openDispatchStore(t, time.Now), Resolver: &fakeResolver{
			entries: map[string][]ports.Entry{page + "/videos": {{ID: "one", Extractor: "youtube", URL: video}}},
			infos:   map[string]domain.Info{video: test.info},
		}}
		channel, err := manager.Add(t.Context(), ChannelAdd{URL: page, Collection: "c"})
		wantErr(t, name, err, nil)
		wantEqual(t, name, channel.Options.Name, test.want)
		// The name is no setting, so a form that does not know it cannot delete it.
		channel.Options.Name, channel.Options.DailyVideos = "", 3
		wantErr(t, "change", manager.Update(t.Context(), channel), nil)
		channel, err = manager.Get(t.Context(), channel.ID)
		wantErr(t, "get", err, nil)
		wantEqual(t, name+" after a change", channel.Options.Name, test.want)
		wantEqual(t, "changed setting", channel.Options.DailyVideos, 3)
	}
}

func TestFeedNamesTheChannel(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, nil)
	h.scan(time.Minute)
	wantEqual(t, "name without a title in the feed", h.stored().Options.Name, "")
	add := func(id, title string) {
		h.site.title = title
		h.site.videos = append(h.site.videos, observedUpload(id, h.now))
		h.scan(time.Hour)
	}
	add("aaaaaaaaaaa", "First name")
	wantEqual(t, "name", h.stored().Options.Name, "First name")
	h.change(func(channel *domain.Channel) { channel.Options.DailyVideos = 7 })
	add("bbbbbbbbbbb", "Second  name\u200b")
	wantEqual(t, "new name", h.stored().Options.Name, "Second name")
	wantEqual(t, "setting that the user changed meanwhile", h.stored().Options.DailyVideos, 7)
	add("ccccccccccc", "")
	wantEqual(t, "name after a feed without a title", h.stored().Options.Name, "Second name")
}
