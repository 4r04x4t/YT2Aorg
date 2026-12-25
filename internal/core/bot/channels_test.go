package bot

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/urlcheck"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	channelAdmin    = 1
	channelOwner    = 2
	channelStranger = 3
	channelUnlisted = 4

	watchedID  = "UC0000000000000000000001"
	watchedURL = "https://www.youtube.com/channel/" + watchedID
)

// channelChat is a bot with a real channel store and the real address policy.
// It records what the bot answers.
type channelChat struct {
	t        *testing.T
	bot      *Bot
	store    *sqlstore.Store
	resolver *channelResolver

	mu      sync.Mutex
	answers []string
}

func (c *channelChat) Send(_ context.Context, _ int64, message ports.TelegramMessage) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answers = append(c.answers, message.Text)
	return 1, nil
}

func (*channelChat) Edit(context.Context, int64, int64, ports.TelegramMessage) error { return nil }
func (*channelChat) Answer(context.Context, string) error                            { return nil }
func (*channelChat) Download(context.Context, string) ([]byte, error)                { return nil, nil }

// channelResolver resolves every handle to the watched channel, after wait. A
// single video is resolved at once.
type channelResolver struct {
	mu           sync.Mutex
	active, peak int
	wait         func(context.Context) error
	err          error
}

func (r *channelResolver) Entries(ctx context.Context, url string, _ domain.FetchOptions) ([]ports.Entry, error) {
	if strings.Contains(url, "watch?v=") {
		return []ports.Entry{{ID: "one", URL: url}}, nil
	}
	r.mu.Lock()
	r.active++
	r.peak = max(r.peak, r.active)
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.active--
		r.mu.Unlock()
	}()
	if r.wait != nil {
		if err := r.wait(ctx); err != nil {
			return nil, err
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	return []ports.Entry{{ID: "one", URL: "https://www.youtube.com/watch?v=one"}}, nil
}

func (r *channelResolver) Probe(context.Context, string, domain.FetchOptions) (domain.Info, error) {
	return domain.Info{ID: "one", ChannelID: watchedID}, nil
}

func newChannelChat(t *testing.T, configure func(*Options)) *channelChat {
	t.Helper()
	store, err := sqlstore.Open(t.Context(), filepath.Join(t.TempDir(), "jobs.sqlite"), sqlstore.WithoutFlush())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	c := &channelChat{t: t, store: store, resolver: &channelResolver{}}
	options := Options{
		Store: store, Resolver: c.resolver, Client: c,
		Channels: &app.ChannelManager{Channels: store, Resolver: c.resolver},
		Users: []User{
			{ID: channelAdmin, Role: RoleAdmin, Language: "en"},
			{ID: channelOwner, Role: RoleUser, Language: "en"},
			{ID: channelStranger, Role: RoleUser, Language: "hu"},
		},
		URLPolicy: urlcheck.New(urlcheck.WithLookup(
			func(context.Context, string, string) ([]netip.Addr, error) {
				return nil, errors.New("no network in tests")
			})),
	}
	if configure != nil {
		configure(&options)
	}
	if c.bot, err = New(options); err != nil {
		t.Fatal(err)
	}
	return c
}

// say sends one message and returns the answer.
func (c *channelChat) say(user int64, text string) string {
	c.t.Helper()
	c.answers = nil
	if err := c.bot.Handle(c.t.Context(), ports.TelegramUpdate{UserID: user, ChatID: user, Text: text}); err != nil {
		c.t.Fatalf("%q: %v", text, err)
	}
	return strings.Join(c.answers, "\n")
}

func (c *channelChat) channel() domain.Channel {
	c.t.Helper()
	channel, err := c.store.GetChannel(c.t.Context(), watchedID)
	if err != nil {
		c.t.Fatal(err)
	}
	return channel
}

func wantAnswer(t *testing.T, answer string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(answer, part) {
			t.Fatalf("answer %q lacks %q", answer, part)
		}
	}
}

func TestChannelsAddDoesNotTakeOverAChannel(t *testing.T) {
	t.Parallel()

	c := newChannelChat(t, nil)
	wantAnswer(t, c.say(channelOwner, "/channels add "+watchedURL+" owner_coll max-videos=1 delay=6h"), "Watching")
	wantAnswer(t, c.say(channelOwner, "/channels pause "+watchedID), "paused")
	before := c.channel()
	for user, want := range map[int64][]string{
		channelOwner:    {"already watched", "/channels set " + watchedID},
		channelAdmin:    {"already watched", "/channels set " + watchedID},
		channelStranger: {"másik felhasználója már figyelteti", "semmi sem változott"},
	} {
		answer := c.say(user, "/channels add "+watchedURL+" other_coll")
		wantAnswer(t, answer, want...)
		if user == channelStranger && strings.Contains(answer, "/channels set") {
			t.Errorf("a stranger was pointed to settings they may not change: %q", answer)
		}
	}
	if after := c.channel(); !reflect.DeepEqual(after, before) {
		t.Fatalf("the channel changed:\n%+v\n%+v", before, after)
	}
}

// Every command on one channel, for its owner, an administrator, another user
// and somebody who is not on the list.
func TestChannelCommandsCheckTheOwner(t *testing.T) {
	t.Parallel()

	commands := map[string]func(domain.Channel) bool{
		"/channels pause " + watchedID:                      func(c domain.Channel) bool { return c.Paused },
		"/channels set " + watchedID + " collection=new":    func(c domain.Channel) bool { return c.Collection == "new" },
		"/channels set " + watchedID + " paused=true":       func(c domain.Channel) bool { return c.Paused },
		"/channels set " + watchedID + " auto=false":        func(c domain.Channel) bool { return !c.Auto },
		"/channels resume " + watchedID:                     func(c domain.Channel) bool { return !c.Paused },
		"/channels remove " + watchedID:                     nil,
		"/channels list":                                    func(domain.Channel) bool { return true },
		"/channels set " + watchedID + " max-videos=5":      func(c domain.Channel) bool { return c.Options.DailyVideos == 5 },
		"/channels set " + watchedID + " quiet=22:00-06:00": func(c domain.Channel) bool { return c.Options.QuietEnd == "06:00" },
	}
	for command, done := range commands {
		for _, user := range []int64{channelOwner, channelAdmin} {
			t.Run(fmt.Sprintf("%s by %d", command, user), func(t *testing.T) {
				c := newChannelChat(t, nil)
				c.say(channelOwner, "/channels add "+watchedURL+" owner_coll")
				if strings.Contains(command, "resume") {
					c.say(channelOwner, "/channels pause "+watchedID)
				}
				before := c.channel()
				for _, refused := range []int64{channelStranger, channelUnlisted} {
					c.wantRefused(refused, c.say(refused, command), before)
				}
				c.wantDone(c.say(user, command), done)
			})
		}
	}
}

// wantDone checks the effect of a command; done is nil for a removal.
func (c *channelChat) wantDone(answer string, done func(domain.Channel) bool) {
	c.t.Helper()
	after, err := c.store.GetChannel(c.t.Context(), watchedID)
	if done == nil {
		if !errors.Is(err, domain.ErrChannelNotFound) {
			c.t.Fatalf("the channel is still there: %v", err)
		}
		return
	}
	if err != nil || !done(after) || !strings.Contains(answer, watchedID) {
		c.t.Fatalf("answer %q, channel %+v, %v", answer, after, err)
	}
}

// wantRefused checks that nothing changed and that the answer tells nothing
// about the channel. Somebody who is not on the list gets no answer at all.
func (c *channelChat) wantRefused(user int64, answer string, before domain.Channel) {
	c.t.Helper()
	if after := c.channel(); !reflect.DeepEqual(after, before) {
		c.t.Fatalf("the channel changed: %+v", after)
	}
	if strings.Contains(answer, watchedID) || user == channelUnlisted && answer != "" {
		c.t.Fatalf("answer = %q", answer)
	}
}

func TestChannelsAddAppliesTheLinkPolicy(t *testing.T) {
	t.Parallel()

	c, watched := newChannelChat(t, nil), 0
	for name, tt := range map[string]struct {
		user      int64
		url, want string
	}{
		"metadata address":          {channelOwner, "http://169.254.169.254/latest/meta-data/", "unsafe or private"},
		"loopback":                  {channelOwner, "http://127.0.0.1:8080/admin", "unsafe or private"},
		"loopback by administrator": {channelAdmin, "http://127.0.0.1:8080/admin", "unsafe or private"},
		"other site":                {channelOwner, "http://93.184.215.14/videos", "administrators only"},
		"not a link":                {channelOwner, "javascript:alert(1)", "not a link that can be watched"},
		"known video site":          {channelOwner, "https://www.twitch.tv/example/videos", "Watching"},
		"youtube live page":         {channelOwner, "https://www.youtube.com/@example/live", "Watching"},
	} {
		t.Run(name, func(t *testing.T) {
			wantAnswer(t, c.say(tt.user, "/channels add "+tt.url+" collection"), tt.want)
			after, err := c.store.ListChannels(t.Context(), domain.ChannelFilter{}, domain.ChannelPage{})
			if err != nil || len(after) != watched != (tt.want == "Watching") {
				t.Fatalf("stored %+v, %v", after, err)
			}
			watched = len(after)
		})
	}
}

// Finding the ID of a large channel takes minutes. However many channels are
// added at once, a lookup stays free for the links of the other users.
func TestChannelsAddLeavesALookupForLinks(t *testing.T) {
	t.Parallel()

	c := newChannelChat(t, nil)
	entered, release := make(chan struct{}, 20), make(chan struct{})
	c.resolver.wait = func(ctx context.Context) error {
		entered <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var group sync.WaitGroup
	for i := range 20 {
		group.Go(func() {
			_ = c.bot.Handle(t.Context(), ports.TelegramUpdate{
				UserID: channelAdmin, ChatID: 1, Text: fmt.Sprintf("/channels add @name%d collection", i),
			})
		})
	}
	<-entered
	wantAnswer(t, c.say(channelOwner, "https://www.youtube.com/watch?v=dQw4w9WgXcQ"), "Archive preview")
	// An address with the permanent ID needs no lookup, so it does not wait either.
	wantAnswer(t, c.say(channelOwner, "/channels add "+watchedURL+" collection"), "Watching")
	close(release)
	group.Wait()
	if c.resolver.peak != 1 {
		t.Fatalf("%d channel lookups at once, want 1", c.resolver.peak)
	}
}

func TestChannelsAddGivesUpOnASlowLookup(t *testing.T) {
	t.Parallel()

	c := newChannelChat(t, func(options *Options) {
		options.MaxConcurrentResolves, options.ResolveTimeout = 1, 5*time.Millisecond
	})
	c.resolver.wait = func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}
	wantAnswer(t, c.say(channelOwner, "/channels add @example collection"), "took too long", "/channel/UC")

	// When all lookups are busy, a new one does not start at all, and the wait
	// for a free one ends as well.
	c.resolver.wait, c.resolver.peak = nil, 0
	release, err := c.bot.intake.ReserveLookup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	wantAnswer(t, c.say(channelOwner, "/channels add @example collection"), "took too long")
	if c.resolver.peak != 0 {
		t.Fatal("a lookup started beyond the limit")
	}
}

// With a single lookup for everything, a channel may keep it only as long as a
// link does.
func TestChannelsAddDoesNotKeepTheOnlyLookup(t *testing.T) {
	t.Parallel()

	for lookups, want := range map[int]time.Duration{1: time.Minute, 2: 10 * time.Minute} {
		t.Run(fmt.Sprint(lookups), func(t *testing.T) {
			c := newChannelChat(t, func(options *Options) {
				options.MaxConcurrentResolves, options.ResolveTimeout = lookups, time.Minute
			})
			c.resolver.wait = func(ctx context.Context) error {
				deadline, ok := ctx.Deadline()
				if left := time.Until(deadline); !ok || left > want || left < want/2 {
					t.Errorf("the lookup may take %s, want %s", left, want)
				}
				return nil
			}
			wantAnswer(t, c.say(channelOwner, "/channels add @example collection"), "Watching")
		})
	}
}

func TestChannelsAddExplainsFailures(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		err  error
		want string
	}{
		"bot check":   {domain.ErrBotCheck, "bot check"},
		"no videos":   {domain.ErrSectionMissing, "permanent address"},
		"no cookies":  {domain.ErrCookiesFile, "cookies file is missing"},
		"unavailable": {domain.ErrUnavailable, "permanent address"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newChannelChat(t, nil)
			c.resolver.err = tt.err
			wantAnswer(t, c.say(channelOwner, "/channels add @example collection"), tt.want)
		})
	}
	c := newChannelChat(t, nil)
	wantAnswer(t, c.say(channelOwner, "/channels add "+watchedURL+" bad!collection"), "Invalid channel setting")
	wantAnswer(t, c.say(channelOwner, "/channels add"), "Use /channels")
	wantAnswer(t, c.say(channelOwner, "/channels add "+watchedURL),
		"/channels add "+watchedURL+" <collection>", "opensource_movies", "test_collection", "at least 50 items")
	wantAnswer(t, c.say(channelOwner, "/channels list"), "No watched channels")
	wantAnswer(t, c.say(channelOwner, "/channels remove"), "Use /channels")
	wantAnswer(t, c.say(channelOwner, "/channels set "+watchedID), "Use /channels")
	wantAnswer(t, c.say(channelOwner, "/channels dance"), "Use /channels")
}

// The schedule in the help text must work exactly as it is written there.
func TestChannelsAcceptTheDocumentedCronExample(t *testing.T) {
	t.Parallel()

	const example = "cron=0 * * * *"
	c := newChannelChat(t, nil)
	for _, lang := range []string{"en", "hu"} {
		if help := c.bot.t(lang, "bot.channels_invalid"); !strings.Contains(help, example) {
			t.Errorf("%s help shows another example: %q", lang, help)
		}
	}
	for name, options := range map[string]string{
		"as documented":        example,
		"before other options": example + " delay=6h",
		"after other options":  "delay=6h " + example,
		"quoted":               `delay=6h cron="0 * * * *"`,
	} {
		t.Run(name, func(t *testing.T) {
			c.say(channelOwner, "/channels remove "+watchedID)
			wantAnswer(t, c.say(channelOwner, "/channels add "+watchedURL+" collection "+options), "Watching")
			if got := c.channel().Options; got.Cron != "0 * * * *" || got.Interval != 0 ||
				(got.Delay == 6*time.Hour) != strings.Contains(options, "delay") {
				t.Fatalf("added options = %+v", got)
			}
			c.say(channelOwner, "/channels set "+watchedID+" interval=1h delay=0s")
			wantAnswer(t, c.say(channelOwner, "/channels set "+watchedID+" "+options), "updated")
			if got := c.channel().Options; got.Cron != "0 * * * *" || got.Interval != 0 {
				t.Fatalf("changed options = %+v", got)
			}
		})
	}
	c.say(channelOwner, "/channels remove "+watchedID)
	for _, wrong := range []string{"cron=0 * * *", "cron=0 * * * * *", "cron=0 * * * delay=6h", "cron=a b c d e"} {
		wantAnswer(t, c.say(channelOwner, "/channels add "+watchedURL+" collection "+wrong), "Invalid channel setting")
	}
}

func TestChannelsLimitHowOftenAUserMayCheck(t *testing.T) {
	t.Parallel()

	c := newChannelChat(t, nil)
	for _, tt := range []struct {
		options string
		refused bool
	}{
		{"interval=1ns", true}, {"interval=4m59s", true}, {"interval=5m", false},
		{"cron=* * * * *", true}, {"cron=*/5 * * * *", false}, {"delay=1h", false},
	} {
		t.Run(tt.options, func(t *testing.T) {
			c.say(channelAdmin, "/channels remove "+watchedID)
			want := "Watching"
			if tt.refused {
				want = "every 5 minutes"
			}
			wantAnswer(t, c.say(channelOwner, "/channels add "+watchedURL+" collection "+tt.options), want)
			c.say(channelAdmin, "/channels remove "+watchedID)
			wantAnswer(t, c.say(channelAdmin, "/channels add "+watchedURL+" collection "+tt.options), "Watching")
		})
	}
	c.say(channelAdmin, "/channels remove "+watchedID)
	c.say(channelOwner, "/channels add "+watchedURL+" collection")
	wantAnswer(t, c.say(channelOwner, "/channels set "+watchedID+" interval=1m"), "every 5 minutes")
	if got := c.channel().Options.Interval; got != 15*time.Minute {
		t.Fatalf("interval = %s", got)
	}
	// An administrator's choice does not lock the owner out of other settings.
	wantAnswer(t, c.say(channelAdmin, "/channels set "+watchedID+" interval=1m"), "updated")
	wantAnswer(t, c.say(channelOwner, "/channels set "+watchedID+" delay=2h"), "updated")
}

func TestChannelsSetEveryOption(t *testing.T) {
	t.Parallel()

	options := map[string]func(domain.Channel) bool{
		"sections=videos,live": func(c domain.Channel) bool {
			return reflect.DeepEqual(c.Options.Sections, []string{"videos", "streams"})
		},
		"interval=2h":       func(c domain.Channel) bool { return c.Options.Interval == 2*time.Hour },
		"delay=90m":         func(c domain.Channel) bool { return c.Options.Delay == 90*time.Minute },
		"max-videos=7":      func(c domain.Channel) bool { return c.Options.DailyVideos == 7 },
		"max-bytes=1000":    func(c domain.Channel) bool { return c.Options.DailyBytes == 1000 },
		"quiet=22:00-06:00": func(c domain.Channel) bool { return c.Options.QuietStart == "22:00" && c.Options.QuietEnd == "06:00" },
		"chat=messages":     func(c domain.Channel) bool { return c.Options.Chat == domain.ChatMessages },
		"backfill=true":     func(c domain.Channel) bool { return c.Options.Backfill },
		"auto=false":        func(c domain.Channel) bool { return !c.Auto },
	}
	added, all := newChannelChat(t, nil), make([]string, 0, len(options))
	for option, applied := range options {
		all = append(all, option)
		added.say(channelOwner, "/channels remove "+watchedID)
		added.say(channelOwner, "/channels add "+watchedURL+" collection")
		wantAnswer(t, added.say(channelOwner, "/channels set "+watchedID+" "+option), "updated")
		if got := added.channel(); !applied(got) {
			t.Errorf("set %s = %+v", option, got)
		}
	}
	added.say(channelOwner, "/channels remove "+watchedID)
	wantAnswer(t, added.say(channelOwner, "/channels add "+watchedURL+" collection "+strings.Join(all, " ")), "Watching")
	for option, applied := range options {
		if got := added.channel(); !applied(got) {
			t.Errorf("add %s = %+v", option, got)
		}
	}
	for _, invalid := range []string{
		"interval=soon", "delay=x", "max-videos=many", "max-bytes=1GiB", "backfill=x", "auto=x", "paused=x",
		"quiet=22:00", "chat=loud", "colour=red", "collection", "sections=nothing", "collection=no!",
	} {
		before := added.channel()
		wantAnswer(t, added.say(channelOwner, "/channels set "+watchedID+" "+invalid), "Invalid channel setting")
		if !reflect.DeepEqual(added.channel(), before) {
			t.Errorf("%s changed the channel", invalid)
		}
	}
	added.say(channelAdmin, "/channels remove "+watchedID)
	added.say(channelStranger, "/channels add "+watchedURL+" collection auto=false")
	wantAnswer(t, added.say(channelStranger, "/channels list"), "Nem automatikus")
	added.say(channelStranger, "/channels pause "+watchedID)
	wantAnswer(t, added.say(channelStranger, "/channels list"), "Szünetel")
}

func TestChannelsListShowsVideosThatNeedAttention(t *testing.T) {
	t.Parallel()

	c := newChannelChat(t, nil)
	c.say(channelOwner, "/channels add "+watchedURL+" collection")
	if answer := c.say(channelOwner, "/channels list"); strings.Contains(answer, "members") {
		t.Fatalf("empty counts are shown: %q", answer)
	}
	for id, state := range map[string]string{"a": ports.ObservationPending, "b": "subscriber_only"} {
		if _, err := c.store.UpsertObservation(t.Context(), domain.ChannelObservation{
			ChannelID: watchedID, VideoID: id, URL: "https://example.test/" + id, Availability: state,
		}); err != nil {
			t.Fatal(err)
		}
	}
	wantAnswer(t, c.say(channelOwner, "/channels list"),
		"Automatic", watchedID, "Waiting: 1", "members only: 1", "unavailable: 0")
}
