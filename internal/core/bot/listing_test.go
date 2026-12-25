package bot

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const bigChannel = "https://www.youtube.com/@big/videos"

// pagedSite needs some time to list a channel, as a site does that delivers it page
// by page.
type pagedSite struct {
	*fakeResolver
	takes time.Duration
	limit time.Duration // of the caller
	err   error
}

func (s *pagedSite) Entries(ctx context.Context, url string, options domain.FetchOptions) ([]ports.Entry, error) {
	if until, ok := ctx.Deadline(); ok {
		s.limit = time.Until(until)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(s.takes):
	}
	if s.err != nil {
		return nil, s.err
	}
	return s.fakeResolver.Entries(ctx, url, options)
}

func channelOf(count int) map[string][]ports.Entry {
	entries := make([]ports.Entry, count)
	for i := range entries {
		entries[i] = ports.Entry{ID: fmt.Sprintf("video%06d", i), Extractor: "youtube", URL: watchURL(i), Title: fmt.Sprintf("Title %d", i)}
	}
	return map[string][]ports.Entry{bigChannel: entries}
}

func pagedBot(t *testing.T, site *pagedSite, change func(*Options)) (*Bot, *fakeTelegramClient) {
	t.Helper()
	bot, client, store := telegramBotWithLimits(t, site, func(options *Options) {
		options.Users = append(options.Users, User{ID: 2, Role: RoleUser, Language: "hu"})
		options.ResolveTimeout = 50 * time.Millisecond
		if change != nil {
			change(options)
		}
	})
	manager := &app.ChannelManager{Channels: store.(ports.ChannelStore), Resolver: site}
	bot.channels = &app.ChannelDesk{Manager: manager, Intake: bot.intake}
	bot.intake.Listings = manager
	bot.listingNotice = 10 * time.Millisecond
	return bot, client
}

// A large channel is read for longer than a video. The chat is told so, and the
// preview takes the place of that message.
func TestLargeChannelMayTakeLonger(t *testing.T) {
	t.Parallel()
	site := &pagedSite{fakeResolver: &fakeResolver{entries: channelOf(3), infos: map[string]domain.Info{watchURL(0): {ID: "video000000", Title: "Title 0", Duration: 60, Filesize: 5}}}, takes: 100 * time.Millisecond}
	bot, client := pagedBot(t, site, nil)
	send(t, bot, 1, bigChannel)
	notice := lastSent(t, client)
	wantText(t, notice.message.Text, "Reading the channel")
	preview := lastEdit(t, client)
	if preview.messageID != notice.messageID || len(preview.message.Buttons) == 0 {
		t.Fatalf("preview = %+v", preview)
	}
	// The title of one video is not the name of the channel.
	wantText(t, preview.message.Text, "Archive preview\n"+bigChannel+"\n", "Videos: 3", "First video: Title 0")
	rejectText(t, preview.message.Text, "Duration", "Size")

	send(t, bot, 1, watchURL(0))
	if len(client.sent) != 2 {
		t.Errorf("%d messages: a link to one video needs no notice", len(client.sent))
	}
}

func TestChannelThatIsNotReadInTime(t *testing.T) {
	t.Parallel()
	site := &pagedSite{fakeResolver: &fakeResolver{}, takes: time.Minute}
	bot, client := pagedBot(t, site, nil)
	send(t, bot, 1, bigChannel)
	text := lastEdit(t, client).message.Text
	wantText(t, text, "too large for a preview", "/channels add "+bigChannel+" preservation backfill=true", "yt2aorg jobs add --collection preservation "+bigChannel)
	rejectText(t, text, "timed out", "ry again later")
	if len(client.sent) != 1 {
		t.Errorf("%d messages, want the notice only: its text is replaced", len(client.sent))
	}
	send(t, bot, 2, bigChannel)
	text = lastEdit(t, client).message.Text
	wantText(t, text, "/channels add "+bigChannel, "backfill=true")
	rejectText(t, text, "jobs add", "config.yaml")
}

// With one lookup for everybody, a channel must not keep all other links waiting.
func TestListingTimeWithOneLookup(t *testing.T) {
	t.Parallel()
	for slots, want := range map[int]time.Duration{1: 50 * time.Millisecond, 2: 500 * time.Millisecond} {
		site := &pagedSite{fakeResolver: &fakeResolver{entries: channelOf(1)}}
		bot, _ := pagedBot(t, site, func(options *Options) { options.MaxConcurrentResolves = slots })
		send(t, bot, 1, bigChannel)
		if site.limit > want || site.limit < want/2 {
			t.Errorf("%d lookups: limit = %s, want about %s", slots, site.limit, want)
		}
	}
}

func TestSecondChannelWhileOneIsRead(t *testing.T) {
	t.Parallel()
	site := &pagedSite{fakeResolver: &fakeResolver{entries: channelOf(1)}}
	bot, client := pagedBot(t, site, nil)
	release, err := bot.channels.Manager.ReserveLookup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	send(t, bot, 1, bigChannel)
	wantText(t, lastEdit(t, client).message.Text, "another large channel", "few minutes")
	release()
	send(t, bot, 1, bigChannel)
	if _, err := bot.channels.Manager.ReserveLookup(t.Context()); err != nil {
		t.Errorf("the lookup is not given back: %v", err)
	}
}

func TestSiteThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	site := &pagedSite{fakeResolver: &fakeResolver{}, err: fmt.Errorf("yt-dlp: %w: timed out", domain.ErrSiteUnreachable)}
	bot, client := pagedBot(t, site, nil)
	bot.listingNotice = time.Minute
	send(t, bot, 1, bigChannel)
	text := lastSent(t, client).message.Text
	wantText(t, text, "did not answer", "few minutes")
	rejectText(t, text, "Check the link")
}

// Every refusal of a large channel names a command that archives all of it, also the
// older videos.
func TestTooManyVideosNameTheWayOut(t *testing.T) {
	for name, archived := range map[string][]string{"none archived": nil, "some archived": {"video000000"}} {
		t.Run(name, func(t *testing.T) {
			bot, client, _, resolver, _ := archivedBot(t, archived...)
			bot.intake.Limits.EntriesPerLink, resolver.entries = 3, channelOf(6)
			bot.users[2] = User{ID: 2, Role: RoleUser, Language: "en"}
			say(t, bot, 1, bigChannel)
			wantText(t, lastSent(t, client).message.Text, "/channels add "+bigChannel+" preservation backfill=true",
				"telegram.max_entries_per_link", "yt2aorg jobs add --collection preservation "+bigChannel)
			bot.intake.Defaults.Collection = ""
			say(t, bot, 2, bigChannel)
			text := lastSent(t, client).message.Text
			wantText(t, text, "/channels add "+bigChannel+" <collection> backfill=true")
			rejectText(t, text, "config.yaml", "jobs add")
		})
	}
}

// The bot, not archive.org, is the one who gave up.
func TestPreviewSaysWhoStoppedLooking(t *testing.T) {
	bot, client, _, resolver, archive := archivedBot(t)
	bot.intake.Limits.LookupTimeout, resolver.entries = 50*time.Millisecond, channelOf(5)
	archive.hang = true
	say(t, bot, 1, bigChannel)
	text := lastSent(t, client).message.Text
	wantText(t, text, "I stopped looking")
	rejectText(t, text, "did not answer")
}

func TestAddedChannelSaysWhatIsLeftOut(t *testing.T) {
	t.Parallel()
	const channel = "https://www.youtube.com/channel/UCaaaaaaaaaaaaaaaaaaaaaa"
	for options, note := range map[string]bool{"": true, " backfill=false": true, " backfill=true": false} {
		bot, client := pagedBot(t, &pagedSite{fakeResolver: &fakeResolver{}}, nil)
		send(t, bot, 1, "/channels add "+channel+" preservation"+options)
		text := lastSent(t, client).message.Text
		wantText(t, text, "Watching channel")
		if strings.Contains(text, "/channels set UCaaaaaaaaaaaaaaaaaaaaaa backfill=true") != note {
			t.Errorf("%q: %s", options, text)
		}
	}
}
