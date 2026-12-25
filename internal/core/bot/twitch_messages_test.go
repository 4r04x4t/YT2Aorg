package bot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// A message that arrives hours later must say which of several videos it is about.
func TestMessagesNameTheirVideo(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	for name, job := range map[string]domain.Job{
		"waits":   {State: domain.JobQueued, ErrorKind: "live_not_finished", NotBefore: time.Now().Add(time.Hour)},
		"failed":  {State: domain.JobFailed, ErrorKind: "unavailable"},
		"skipped": {State: domain.JobSkipped, ErrorKind: "members_only"},
		"blocked": {State: domain.JobBlocked, ErrorKind: "identifier_taken"},
	} {
		job.ID, job.URL, job.Options.Title = "job-1", twitchVideoURL(7), "examplestreamer: An evening"
		for _, lang := range []string{"en", "hu"} {
			text := bot.completionText(lang, job)
			if name == "waits" {
				text = bot.progressText(lang, job)
			}
			if !strings.HasPrefix(text, "examplestreamer: An evening\n"+job.URL+"\n") {
				t.Errorf("%s, %s: %q", name, lang, text)
			}
			job.Options.Title = ""
			if name != "waits" && !strings.HasPrefix(bot.completionText(lang, job), job.URL+"\n") {
				t.Errorf("%s, %s: without a title: %q", name, lang, bot.completionText(lang, job))
			}
			job.Options.Title = "examplestreamer: An evening"
		}
	}
	// A list names the video in the line above.
	list := bot.formatTelegramJob("en", 1, domain.Job{ID: "job-1", URL: twitchVideoURL(7), State: domain.JobFailed, ErrorKind: "unavailable"})
	if strings.Count(list, twitchVideoURL(7)) != 1 {
		t.Errorf("list %q", list)
	}
}

func TestQueuedJobsKeepTheirTitle(t *testing.T) {
	t.Parallel()

	bot, client, store := twitchBot(t, twitchResolver(20, 10), "en", "opensource_movies")
	send(t, bot, 1, twitchArchivesURL)
	tap(t, bot, lastSent(t, client), "archive:")
	titles := map[string]string{}
	for _, job := range storedJobs(t, store) {
		titles[job.URL] = job.Options.Title
	}
	if len(titles) != 2 || titles[twitchVideoURL(1)] != "Broadcast 1" || titles[twitchVideoURL(2)] != "Broadcast 2" {
		t.Errorf("titles %v", titles)
	}
}

// The ordinary link of a channel leads to a running stream, too.
func TestPreviewOfAChannelSaysThatABeginningIsMissing(t *testing.T) {
	t.Parallel()

	stream := links.TwitchStreamURL("examplestreamer", twitchStreamID)
	for lang, want := range map[string]string{
		"en": "running since 2026-12-23 11:05 UTC, and Twitch keeps no public video of it", "hu": "2026-12-23 11:05 UTC óta tart, és a Twitch nem őriz meg róla",
	} {
		resolver := twitchResolver(20, 10)
		resolver.entries[twitchChannelURL] = append(resolver.entries[twitchChannelURL], ports.Entry{
			ID: twitchStreamID, Extractor: "twitch:stream", URL: stream, Kind: domain.JobLive, Running: true, StartedAt: twitchNow.Add(-3 * time.Hour),
		})
		bot, client, _ := twitchBot(t, resolver, lang, "opensource_movies")
		send(t, bot, 1, twitchChannelURL)
		text := lastSent(t, client).message.Text
		wantText(t, text, "Broadcast 1", want)
		checkRendered(t, text)
	}
}

func TestPreviewForSubscribersSaysThatTheVideoIsSkipped(t *testing.T) {
	t.Parallel()

	for lang, want := range map[string]string{"en": "It is skipped, unless", "hu": "Kimarad"} {
		resolver := twitchResolver(2)
		told := resolver.infos[twitchVideoURL(1)]
		told.Availability = "subscriber_only"
		resolver.infos[twitchVideoURL(1)] = told
		bot, client, _ := twitchBot(t, resolver, lang, "opensource_movies")
		send(t, bot, 1, twitchVideoURL(1))
		wantText(t, lastSent(t, client).message.Text, want)
	}
}

func TestDirectStreamMessages(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	stream := links.TwitchStreamURL("examplestreamer", twitchStreamID)
	soon := time.Now().Add(5 * time.Minute)
	chat := domain.JobOptions{Chat: domain.ChatMessages}
	for name, tt := range map[string]struct {
		job    domain.Job
		en, hu string
		none   string
	}{
		"site rests": {domain.Job{URL: stream, Kind: domain.JobLive, State: domain.JobQueued, ErrorKind: "bot_check", NotBefore: soon},
			"the stream is not recorded, and that part is lost", "az a rész elvész", "do not have to do anything"},
		"site rests, a video": {domain.Job{URL: twitchVideoURL(1), State: domain.JobQueued, ErrorKind: "bot_check", NotBefore: soon},
			"do not have to do anything", "nincs teendője", "is lost"},
		"end missed": {domain.Job{URL: stream, Kind: domain.JobLive, State: domain.JobDone, ErrorKind: app.RecordingIncompleteKind, Identifier: "twitch-stream-1"},
			"the end of the stream is missing", "az adás vége hiányzik", "no chat"},
		"no chat": {domain.Job{URL: stream, Kind: domain.JobLive, State: domain.JobDone, Identifier: "twitch-stream-1", Options: chat},
			"The item has no chat", "nincs csevegés", "end of the stream"},
		"chat of a broadcast": {domain.Job{URL: twitchVideoURL(1), Kind: domain.JobLive, State: domain.JobDone, Identifier: "twitch-vod-v1", Options: chat},
			"Archived", "twitch-vod-v1", "no chat"},
	} {
		tt.job.ID = "job-1"
		for lang, want := range map[string]string{"en": tt.en, "hu": tt.hu} {
			text := bot.completionText(lang, tt.job)
			if tt.job.State == domain.JobQueued {
				text = bot.progressText(lang, tt.job)
			}
			if checkRendered(t, text); !strings.Contains(text, want) || lang == "en" && strings.Contains(text, tt.none) {
				t.Errorf("%s: %q, want %q and not %q", name, text, want, tt.none)
			}
		}
	}
}

func TestUnknownTwitchChannel(t *testing.T) {
	t.Parallel()

	for lang, want := range map[string]string{"en": "Twitch knows no channel with this name", "hu": "A Twitch nem ismer ilyen nevű csatornát"} {
		resolver := twitchResolver()
		resolver.listErr[twitchChannelURL] = domain.ErrUnavailable
		resolver.probeErr[twitchVideoURL(1)] = domain.ErrUnavailable
		bot, client, _ := twitchBot(t, resolver, lang, "opensource_movies")
		send(t, bot, 1, twitchChannelURL)
		wantText(t, lastSent(t, client).message.Text, want)
		send(t, bot, 1, twitchVideoURL(1))
		rejectText(t, lastSent(t, client).message.Text, want)
	}
}

// checkingResolver also answers whether a channel exists.
type checkingResolver struct {
	*countingResolver
	err error
}

func (r *checkingResolver) CheckChannel(context.Context, string, domain.FetchOptions) error {
	return r.err
}

func TestChannelsAddAsksWhetherTheChannelExists(t *testing.T) {
	t.Parallel()

	resolver := &checkingResolver{countingResolver: twitchResolver(), err: domain.ErrUnavailable}
	c := newChannelChat(t, func(options *Options) {
		options.Resolver = resolver
		options.Channels.Resolver = resolver
	})
	wantAnswer(t, c.say(channelOwner, "/channels add twitch.tv/nosuchchannel opensource_movies"), "Twitch knows no channel with this name")
	wantAnswer(t, c.say(channelOwner, "/channels list"), "No watched channels")
	resolver.err = errors.New("connection refused")
	wantAnswer(t, c.say(channelOwner, "/channels add twitch.tv/examplestreamer opensource_movies"), "Watching channel", "not known yet whether this channel exists")
	wantAnswer(t, c.say(channelOwner, "/channels list"), "Problem: Twitch did not answer. Failed checks in a row: 1")
	resolver.err = nil
	answer := c.say(channelOwner, "/channels add twitch.tv/another opensource_movies")
	rejectText(t, answer, "not known yet")
}

func TestChannelTroubleIsTold(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestBot(t)
	since := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
	channel := domain.Channel{ID: "twitch-examplestreamer", UserID: 1, ChatID: 1}
	health := app.ChannelHealth{Trouble: app.TroubleUnknown, Failures: 3, Since: since}
	if err := bot.ChannelTrouble(t.Context(), channel, health); err != nil {
		t.Fatal(err)
	}
	text := lastSent(t, client).message.Text
	wantText(t, text, "Watched channel twitch-examplestreamer", "Twitch knows no channel with this name", "in a row: 3, since 2026-12-23 20:00 UTC")
	checkRendered(t, text)
	before := len(client.sent)
	channel.ChatID = 0 // added on the command line
	if err := bot.ChannelTrouble(t.Context(), channel, health); err != nil || len(client.sent) != before {
		t.Errorf("%d messages, %v", len(client.sent)-before, err)
	}
	notes := bot.twitchStates("en", app.ChannelVideoStates{OverLimit: 2, Health: health, NextDeletionFrom: since, NextDeletion: since.AddDate(0, 1, 0)})
	wantText(t, strings.Join(notes, "\n"), "never archived: 2 of", "between about 2026-12-23 and 2027-01-23", "Problem: Twitch knows no channel")
}

// While Twitch is paused, nothing of its channels is checked or archived.
func TestChannelListShowsAPause(t *testing.T) {
	t.Parallel()

	c := newChannelChat(t, func(options *Options) {
		options.Resolver = twitchResolver()
		options.Pauses, _ = options.Store.(PauseLister)
	})
	c.say(channelOwner, "/channels add "+twitchArchivesURL+" opensource_movies")
	for _, site := range []string{"twitch.tv", "youtube.com"} {
		if err := c.store.PauseSite(t.Context(), site, time.Now().Add(5*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	answer := c.say(channelOwner, "/channels list")
	wantAnswer(t, answer, "twitch-examplestreamer", "All videos from twitch.tv are paused until", "(in 5 min)")
	rejectText(t, answer, "youtube.com")
}

// The deletion that matters is that of the oldest broadcast which is not archived. An
// archived one still shows how long the channel keeps them. The link of an archived one
// is answered without a question to Twitch.
func TestPreviewLeavesArchivedBroadcastsOut(t *testing.T) {
	t.Parallel()

	resolver := twitchResolver(53, 20, 10)
	bot, client, _ := twitchBot(t, resolver, "en", app.TestCollection)
	bot.intake.Archived = app.ArchivedVideos{Archive: &heldArchive{ids: []string{"v1"}}, Items: plainItems{}}
	send(t, bot, 1, twitchArchivesURL)
	text := lastSent(t, client).message.Text
	wantText(t, text, "The oldest one here is from 2026-12-03", "deleted on about 2027-02-01")
	rejectText(t, text, "2026-10-31")

	resolver.listings, resolver.probed = 0, nil
	send(t, bot, 1, "https://m.twitch.tv/videos/1?t=1h")
	text = lastSent(t, client).message.Text
	wantText(t, text, "https://archive.org/details/youtube-v1")
	if resolver.listings+len(resolver.probed) > 0 {
		t.Errorf("%d listings and %d lookups for an archived video", resolver.listings, len(resolver.probed))
	}
}
