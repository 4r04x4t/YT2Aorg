package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type fakeChannelService struct {
	added    app.ChannelAdd
	updated  domain.Channel
	removed  string
	paused   string
	resumed  string
	channels []domain.Channel
	closed   bool
	closeErr error
	listErr  error
	addErr   error
}

func (f *fakeChannelService) Add(_ context.Context, input app.ChannelAdd) (domain.Channel, error) {
	f.added = input
	if f.addErr != nil {
		return domain.Channel{}, f.addErr
	}
	return domain.Channel{
		ID: "UC0000000000000000000001", URL: input.URL,
		Collection: input.Collection, Options: input.Options, Auto: input.Auto,
	}, nil
}

func (f *fakeChannelService) Get(context.Context, string) (domain.Channel, error) {
	return f.channels[0], nil
}

func (f *fakeChannelService) List(
	_ context.Context,
	_ domain.ChannelFilter,
	_ domain.ChannelPage,
) ([]domain.Channel, error) {
	return append([]domain.Channel(nil), f.channels...), f.listErr
}

func (f *fakeChannelService) Update(_ context.Context, channel domain.Channel) error {
	f.updated = channel
	return nil
}

func (f *fakeChannelService) Pause(_ context.Context, id string) error {
	f.paused = id
	return nil
}

func (f *fakeChannelService) Resume(_ context.Context, id string) error {
	f.resumed = id
	return nil
}

func (f *fakeChannelService) Remove(_ context.Context, id string) error {
	f.removed = id
	return nil
}

func (f *fakeChannelService) Close() error {
	f.closed = true
	return f.closeErr
}

func TestChannelsAdd(t *testing.T) {
	t.Parallel()

	service, deps := channelServiceHarness()
	code, out, errOut := runWith(t, deps,
		"channels", "add", "https://www.youtube.com/@invented",
		"--collection", "preservation",
		"--sections", "videos,streams",
		"--interval", "30m",
		"--delay", "6h",
		"--quiet", "22:00-06:00",
		"--max-videos", "20",
		"--max-bytes", "20GiB",
		"--backfill",
		"--chat", "messages+avatars",
	)
	if code != ExitOK || errOut != "" || !strings.Contains(out, "UC0000000000000000000001") {
		t.Fatalf("add: code=%d out=%q stderr=%q", code, out, errOut)
	}
	added := service.added
	if added.Collection != "preservation" || !added.Auto ||
		added.Options.Interval != 30*time.Minute || added.Options.Delay != 6*time.Hour ||
		added.Options.QuietStart != "22:00" || added.Options.QuietEnd != "06:00" ||
		added.Options.DailyVideos != 20 || added.Options.DailyBytes != 20<<30 ||
		!added.Options.Backfill || added.Options.Chat != domain.ChatMessagesAndAvatars ||
		len(added.Options.Sections) != 2 {
		t.Fatalf("added = %+v", added)
	}
	assertLocalChannelOwner(t, added)
}

func assertLocalChannelOwner(t *testing.T, added app.ChannelAdd) {
	t.Helper()
	if added.UserID != domain.LocalAccessOwner {
		t.Fatalf("channel owner = %d, want local owner", added.UserID)
	}
}

func TestChannelsList(t *testing.T) {
	t.Parallel()

	service, deps := channelServiceHarness()
	code, out, errOut := runWith(t, deps, "channels", "list")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "old") {
		t.Fatalf("list: code=%d out=%q stderr=%q", code, out, errOut)
	}
	if !service.closed {
		t.Fatal("channel service was not closed")
	}
}

func TestChannelsSet(t *testing.T) {
	t.Parallel()

	service, deps := channelServiceHarness()
	code, out, errOut := runWith(t, deps,
		"channels", "set", service.channels[0].ID,
		"--collection", "science", "--auto=false", "--interval", "1h",
		"--chat", "off", "--backfill=false")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "updated") {
		t.Fatalf("set: code=%d out=%q stderr=%q", code, out, errOut)
	}
	if service.updated.Collection != "science" || service.updated.Auto ||
		service.updated.Options.Interval != time.Hour ||
		service.updated.Options.Chat != domain.ChatOff || service.updated.Options.Backfill {
		t.Fatalf("updated = %+v", service.updated)
	}
}

func channelServiceHarness() (*fakeChannelService, Deps) {
	service := &fakeChannelService{channels: []domain.Channel{{
		ID:         "UC0000000000000000000001",
		URL:        "https://www.youtube.com/channel/UC0000000000000000000001",
		Collection: "old", Auto: true,
		Options: domain.ChannelOptions{
			Sections: []string{"videos"}, Interval: 15 * time.Minute,
		},
	}}}
	deps := Deps{
		Lang: "en",
		NewChannels: func(context.Context, config.Config, config.Paths) (ChannelService, error) {
			return service, nil
		},
	}
	return service, deps
}

func TestChannelsSetAllPolicyFieldsAndCron(t *testing.T) {
	t.Parallel()

	service, deps := channelServiceHarness()
	code, _, errOut := runWith(t, deps,
		"channels", "set", service.channels[0].ID,
		"--sections", "shorts,streams",
		"--cron", "*/15 * * * *",
		"--quiet", "22:00-06:00",
		"--delay", "2h",
		"--max-videos", "5",
		"--max-bytes", "1GiB",
		"--backfill=true",
	)
	if code != ExitOK || errOut != "" {
		t.Fatalf("set: code=%d stderr=%q", code, errOut)
	}
	options := service.updated.Options
	if len(options.Sections) != 2 || options.Cron != "*/15 * * * *" ||
		options.QuietStart != "22:00" || options.QuietEnd != "06:00" ||
		options.Delay != 2*time.Hour || options.DailyVideos != 5 ||
		options.DailyBytes != 1<<30 || !options.Backfill {
		t.Fatalf("policy = %+v", options)
	}

	service, deps = channelServiceHarness()
	code, _, errOut = runWith(t, deps,
		"channels", "add", "https://example.test/channel",
		"--collection", "preservation", "--cron", "0 * * * *")
	if code != ExitOK || errOut != "" {
		t.Fatalf("add cron: code=%d stderr=%q", code, errOut)
	}
	if service.added.Options.Interval != 0 || service.added.Options.Cron != "0 * * * *" {
		t.Fatalf("cron options = %+v", service.added.Options)
	}
}

func TestChannelsPauseResumeRemove(t *testing.T) {
	t.Parallel()

	service := &fakeChannelService{channels: []domain.Channel{{
		ID: "channel-1", Collection: "old",
		Options: domain.ChannelOptions{Interval: 15 * time.Minute},
	}}}
	deps := Deps{
		Lang: "en",
		NewChannels: func(context.Context, config.Config, config.Paths) (ChannelService, error) {
			return service, nil
		},
	}
	for _, command := range [][]string{
		{"channels", "pause", "channel-1"},
		{"channels", "resume", "channel-1"},
		{"channels", "remove", "channel-1"},
	} {
		code, _, errOut := runWith(t, deps, command...)
		if code != ExitOK || errOut != "" {
			t.Fatalf("%v: code=%d stderr=%q", command, code, errOut)
		}
	}
	if service.paused != "channel-1" || service.resumed != "channel-1" || service.removed != "channel-1" {
		t.Fatalf("actions = paused %q resumed %q removed %q",
			service.paused, service.resumed, service.removed)
	}
}

func TestChannelsRequireWiredServiceAndValidFlags(t *testing.T) {
	t.Parallel()

	code, _, errOut := runWith(t, Deps{Lang: "en"}, "channels", "list")
	if code != ExitError || !strings.Contains(errOut, errNotWired.Error()) {
		t.Fatalf("unwired: code=%d stderr=%q", code, errOut)
	}
	service := &fakeChannelService{channels: []domain.Channel{{ID: "id"}}}
	deps := Deps{
		Lang: "en",
		NewChannels: func(context.Context, config.Config, config.Paths) (ChannelService, error) {
			return service, nil
		},
	}
	code, _, errOut = runWith(t, deps, "channels", "add", "https://example.test", "--collection", "x", "--max-bytes", "huge")
	if code != ExitError || !strings.Contains(errOut, "size") {
		t.Fatalf("bad size: code=%d stderr=%q", code, errOut)
	}
	for _, args := range [][]string{
		{"channels", "add", "https://example.test", "--collection", "x", "--quiet", "bad"},
		{"channels", "add", "https://example.test", "--collection", "x", "--sections", "unknown"},
		{"channels", "add", "https://example.test", "--collection", "x", "--delay", "-1s"},
	} {
		code, _, errOut = runWith(t, deps, args...)
		if code != ExitError {
			t.Errorf("%v code=%d stderr=%q", args, code, errOut)
		}
	}
}

func TestChannelsSurfacesEmptyAndServiceErrors(t *testing.T) {
	t.Parallel()

	empty := &fakeChannelService{}
	emptyDeps := Deps{
		Lang: "en",
		NewChannels: func(context.Context, config.Config, config.Paths) (ChannelService, error) {
			return empty, nil
		},
	}
	code, out, errOut := runWith(t, emptyDeps, "channels", "list")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "No watched") {
		t.Fatalf("empty list: code=%d out=%q stderr=%q", code, out, errOut)
	}

	factoryErr := errors.New("channel database unavailable")
	code, _, errOut = runWith(t, Deps{
		Lang: "en",
		NewChannels: func(context.Context, config.Config, config.Paths) (ChannelService, error) {
			return nil, factoryErr
		},
	}, "channels", "list")
	if code != ExitError || !strings.Contains(errOut, factoryErr.Error()) {
		t.Fatalf("factory error: code=%d stderr=%q", code, errOut)
	}

	nilDeps := Deps{
		Lang: "en",
		NewChannels: func(context.Context, config.Config, config.Paths) (ChannelService, error) {
			return nil, nil
		},
	}
	code, _, errOut = runWith(t, nilDeps, "channels", "list")
	if code != ExitError {
		t.Fatalf("nil service code=%d stderr=%q", code, errOut)
	}

	broken := &fakeChannelService{channels: []domain.Channel{{ID: "id"}}, listErr: errors.New("list failed")}
	code, _, errOut = runWith(t, Deps{
		Lang: "en",
		NewChannels: func(context.Context, config.Config, config.Paths) (ChannelService, error) {
			return broken, nil
		},
	}, "channels", "list")
	if code != ExitError || !strings.Contains(errOut, "list failed") {
		t.Fatalf("list error: code=%d stderr=%q", code, errOut)
	}
}
