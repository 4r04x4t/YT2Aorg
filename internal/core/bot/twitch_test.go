package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	twitchChannelURL  = "https://www.twitch.tv/examplestreamer"
	twitchArchivesURL = twitchChannelURL + "/videos?filter=archives&sort=time"
	twitchStreamID    = "316341660369"
)

var twitchNow = time.Date(2026, time.December, 23, 14, 5, 0, 0, time.UTC)

func twitchVideoURL(number int) string { return fmt.Sprintf("https://www.twitch.tv/videos/%d", number) }

func twitchInfo(number int, status string, started time.Time) domain.Info {
	return domain.Info{
		ID: fmt.Sprintf("v%d", number), Extractor: "twitch:vod", WebpageURL: twitchVideoURL(number),
		Title: fmt.Sprintf("Broadcast %d", number), LiveStatus: status, KeptBySite: status == "is_live",
		StreamID: "900000", Duration: 7200, FilesizeApprox: 1_000,
		Raw: fmt.Appendf(nil, `{"uploader_id":"examplestreamer","timestamp":%d}`, started.Unix()),
	}
}

func twitchStreamInfo(started time.Time) domain.Info {
	info := twitchInfo(0, "is_live", started)
	info.ID, info.Extractor, info.KeptBySite = twitchStreamID, "twitch:stream", false
	info.WebpageURL = links.TwitchStreamURL("examplestreamer", twitchStreamID)
	return info
}

// countingResolver counts the listings, which cost a request of their own.
type countingResolver struct {
	fakeResolver
	listings int
	listErr  map[string]error
}

func (r *countingResolver) Entries(ctx context.Context, url string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	r.listings++
	if err := r.listErr[url]; err != nil {
		return nil, err
	}
	return r.fakeResolver.Entries(ctx, url, fetch)
}

// twitchResolver knows a channel with past broadcasts that began the given number
// of days ago.
func twitchResolver(days ...int) *countingResolver {
	r := &countingResolver{fakeResolver: fakeResolver{
		entries: map[string][]ports.Entry{}, infos: map[string]domain.Info{}, probeErr: map[string]error{},
	}, listErr: map[string]error{}}
	for i, age := range days {
		started := twitchNow.Add(-time.Duration(age) * 24 * time.Hour)
		info := twitchInfo(i+1, "was_live", started)
		r.infos[info.WebpageURL] = info
		r.entries[twitchArchivesURL] = append(r.entries[twitchArchivesURL], ports.Entry{
			ID: info.ID, Extractor: info.Extractor, URL: info.WebpageURL, Title: info.Title, StartedAt: started, Expires: true,
		})
	}
	r.entries[twitchChannelURL] = r.entries[twitchArchivesURL]
	return r
}

func twitchBot(t *testing.T, resolver ports.Resolver, lang, collection string) (*Bot, *fakeTelegramClient, ports.JobStore) {
	t.Helper()
	store, client := openDispatchStore(t, func() time.Time { return twitchNow }), &fakeTelegramClient{}
	bot := mustBot(t, store, resolver, client, func(options *Options) {
		options.Users[0].Language = lang
		options.DefaultOptions.Collection = collection
		options.Now = func() time.Time { return twitchNow }
	})
	return bot, client, store
}

// The link of a channel's past broadcasts: one preview, one tap, one job for each,
// and the one that Twitch deletes first runs first.
func TestBotArchivesPastBroadcasts(t *testing.T) {
	t.Parallel()

	resolver := twitchResolver(53, 46, 45, 40, 30, 20, 10, 5, 1)
	bot, client, store := twitchBot(t, resolver, "en", "opensource_movies")
	other := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
	send(t, bot, 1, twitchArchivesURL)
	preview := lastSent(t, client)
	// Twitch shows one that is older than 14 days, so it keeps them for 60.
	wantText(t, preview.message.Text, "Videos: 9", "from 2026-10-31", "deleted on about 2026-12-30", "oldest are archived first")
	rejectText(t, preview.message.Text, "public", "running", "test_collection")
	if len(resolver.probed) != 1 {
		t.Errorf("%d videos were looked up, want one", len(resolver.probed))
	}
	tap(t, bot, preview, "archive:")
	wantText(t, lastEdit(t, client).message.Text, "Queued 9 video job(s)")
	for i := range 9 {
		job, ok, err := store.Lease(t.Context(), "worker", time.Hour)
		if err != nil || !ok || job.URL != twitchVideoURL(i+1) || job.Kind != domain.JobVideo {
			t.Fatalf("job %d = %s, %t, %v", i+1, job.URL, ok, err)
		}
	}
	if job, _, err := store.Lease(t.Context(), "worker", time.Hour); err != nil || job.ID != other.ID {
		t.Errorf("last job = %s, %v; want the video that nobody deletes", job.URL, err)
	}
}

// A link to one video needs no listing, whatever form it has.
func TestBotLooksUpATwitchVideoOnce(t *testing.T) {
	t.Parallel()

	for lang, want := range map[string]string{"en": "between about 2026-12-28 and 2027-02-19", "hu": "2026-12-28 és 2027-02-19 között"} {
		resolver := twitchResolver(2)
		bot, client, store := twitchBot(t, resolver, lang, "opensource_movies")
		send(t, bot, 1, "https://m.twitch.tv/videos/1?t=1h2m")
		text := lastSent(t, client).message.Text
		wantText(t, text, "Broadcast 1", want)
		rejectText(t, text, "public", "nyilvános")
		checkRendered(t, text)
		if resolver.listings != 0 || len(resolver.probed) != 1 {
			t.Errorf("%d listings and %d lookups, want one lookup", resolver.listings, len(resolver.probed))
		}
		tap(t, bot, lastSent(t, client), "archive:")
		if jobs := storedJobs(t, store); len(jobs) != 1 || jobs[0].URL != twitchVideoURL(1) ||
			!jobs[0].NotBefore.Equal(twitchNow.Add(-48*time.Hour)) {
			t.Errorf("jobs = %+v", jobs)
		}
	}
}

func TestBotExplainsRunningTwitchStreams(t *testing.T) {
	t.Parallel()

	const live = twitchChannelURL + "/live"
	started := twitchNow.Add(-3 * time.Hour)
	kept := ports.Entry{ID: "v7", Extractor: "twitch:vod", URL: twitchVideoURL(7), Running: true, Expires: true}
	stream := twitchStreamInfo(started)
	direct := ports.Entry{ID: twitchStreamID, Extractor: "twitch:stream", URL: stream.WebpageURL, Kind: domain.JobLive, Running: true}
	recorded := twitchInfo(7, "is_live", started)
	recorded.KeptBySite = false // twitch.live: record
	for _, tt := range []struct {
		name          string
		entries       []ports.Entry
		infos         []domain.Info
		preview       []string
		never         []string
		queued        []string
		url           string
		kind          domain.JobKind
		notBefore     time.Time
		failingLookup bool
	}{
		{name: "kept", entries: []ports.Entry{kept}, infos: []domain.Info{twitchInfo(7, "is_live", started)},
			preview: []string{"waits for the end", "from the beginning"}, never: []string{"recording", "deleted"},
			queued: []string{"Queued 1 video job(s)", "One stream is still running"},
			url:    twitchVideoURL(7), kind: domain.JobVideo, notBefore: started},
		{name: "not kept", entries: []ports.Entry{direct}, infos: []domain.Info{stream},
			preview: []string{"running since 2026-12-23 11:05 UTC", "no public video", "from now on"}, never: []string{"offers it"},
			queued: []string{"Queued 1 live recording(s)"}, url: stream.WebpageURL, kind: domain.JobLive},
		{name: "recorded because the settings say so", entries: []ports.Entry{kept}, infos: []domain.Info{recorded},
			preview: []string{"live now", "from the beginning if"}, never: []string{"no public video", "waits for the end"},
			queued: []string{"Queued 1 live recording(s)"}, url: twitchVideoURL(7), kind: domain.JobLive},
		{name: "kept, with others", entries: append(twitchResolver(9, 2).entries[twitchChannelURL], kept),
			infos:   []domain.Info{twitchInfo(7, "is_live", started)},
			preview: []string{"Videos: 3", "One of the videos is a stream that is still running", "from 2026-12-14", "between about"},
			queued:  []string{"Queued 3 video job(s)", "One stream is still running"},
			url:     twitchVideoURL(7), kind: domain.JobVideo, notBefore: started},
		{name: "kept, with others, without an answer", entries: append(twitchResolver(9, 2).entries[twitchChannelURL], kept),
			failingLookup: true, preview: []string{"One of the videos is a stream that is still running"},
			queued: []string{"Queued 3 video job(s)", "One stream is still running"}, url: twitchVideoURL(7), kind: domain.JobVideo},
		{name: "recorded because the settings say so, with others",
			entries: append(twitchResolver(9, 2).entries[twitchChannelURL], ports.Entry{ID: "v7", Extractor: "twitch:vod",
				URL: twitchVideoURL(7), Kind: domain.JobLive, Running: true, Expires: true}),
			preview: []string{"it is recorded live"}, never: []string{"no public video", "still running"},
			queued: []string{"Queued 1 live recording(s)"}, url: twitchVideoURL(7), kind: domain.JobLive},
		{name: "not kept, with others", entries: append(twitchResolver(9, 2).entries[twitchChannelURL], direct),
			preview: []string{"Videos: 3", "it is recorded live"}, never: []string{"still running"},
			queued: []string{"Queued 2 video job(s)", "Queued 1 live recording(s)"}, url: stream.WebpageURL, kind: domain.JobLive},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			resolver := twitchResolver(9, 2)
			resolver.entries[live] = tt.entries
			for _, info := range tt.infos {
				resolver.infos[info.WebpageURL] = info
			}
			if tt.failingLookup {
				resolver.probeErr[twitchVideoURL(7)] = errors.New("no answer")
			}
			bot, client, store := twitchBot(t, resolver, "en", "opensource_movies")
			send(t, bot, 1, live)
			text := lastSent(t, client).message.Text
			wantText(t, text, tt.preview...)
			rejectText(t, text, tt.never...)
			tap(t, bot, lastSent(t, client), "archive:")
			wantText(t, lastEdit(t, client).message.Text, tt.queued...)
			for _, job := range storedJobs(t, store) {
				if job.URL == tt.url {
					if job.Kind != tt.kind || !job.NotBefore.Equal(tt.notBefore) {
						t.Errorf("job = %s due %s, want %s due %s", job.Kind, job.NotBefore, tt.kind, tt.notBefore)
					}
					return
				}
			}
			t.Errorf("no job for %s", tt.url)
		})
	}
}

// Nobody keeps a broadcast that goes to the collection for trials. The warning
// follows the collection that the user selects in the preview.
func TestBotWarnsAboutTheTestCollection(t *testing.T) {
	t.Parallel()

	for lang, want := range map[string]string{"en": "Careful: archive.org deletes", "hu": "Vigyázat: az archive.org"} {
		bot, client, _ := twitchBot(t, twitchResolver(2), lang, "opensource_movies")
		send(t, bot, 1, twitchVideoURL(1))
		preview := lastSent(t, client)
		rejectText(t, preview.message.Text, "test_collection")
		tap(t, bot, preview, "collection:")
		send(t, bot, 1, app.TestCollection)
		wantText(t, lastEdit(t, client).message.Text, want)
	}
	resolver := twitchResolver()
	clip := "https://clips.twitch.tv/InventedClip-1"
	resolver.infos[clip] = domain.Info{ID: "1", Extractor: "twitch:clips", WebpageURL: clip, Title: "Clip"}
	bot, client, _ := twitchBot(t, resolver, "en", app.TestCollection)
	send(t, bot, 1, clip)
	rejectText(t, lastSent(t, client).message.Text, "Careful", "deletes") // clips stay on Twitch
}

func TestBotExplainsTwitchRefusals(t *testing.T) {
	t.Parallel()

	const live = twitchChannelURL + "/live"
	for lang, want := range map[string]struct{ offline, refused, shown string }{
		"en": {"Nothing is running there", "Only subscribers of the Twitch channel", "It is skipped, unless"},
		"hu": {"nincs felvehető adás", "csak a Twitch-csatorna előfizetői", "Kimarad"},
	} {
		resolver := twitchResolver(2, 1)
		resolver.listErr[live] = domain.ErrNotLive
		resolver.probeErr[twitchVideoURL(1)] = domain.ErrMembersOnly
		told := resolver.infos[twitchVideoURL(2)]
		told.Availability = "subscriber_only"
		resolver.infos[twitchVideoURL(2)] = told
		bot, client, _ := twitchBot(t, resolver, lang, "opensource_movies")
		send(t, bot, 1, live)
		wantText(t, lastSent(t, client).message.Text, want.offline)
		send(t, bot, 1, twitchVideoURL(1))
		wantText(t, lastSent(t, client).message.Text, want.refused)
		send(t, bot, 1, twitchVideoURL(2)) // the login of the server opens it
		wantText(t, lastSent(t, client).message.Text, want.shown)
	}
}

func TestTwitchJobsAreExplained(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	stream := links.TwitchStreamURL("examplestreamer", twitchStreamID)
	for _, tt := range []struct {
		job  domain.Job
		en   []string
		hu   []string
		none []string
	}{
		{job: domain.Job{URL: stream, State: domain.JobSkipped, ErrorKind: "not_live"},
			en: []string{"The stream is over", "/channels add"}, hu: []string{"Az adás véget ért", "/channels add"}, none: []string{"server", "Retry"}},
		{job: domain.Job{URL: stream, State: domain.JobSkipped, ErrorKind: "live_handed_over"},
			en: []string{"Another job archives all of it", "do not have to do anything"}, hu: []string{"Egy másik feladat", "Nincs semmi teendő"}},
		{job: domain.Job{URL: twitchVideoURL(1), State: domain.JobSkipped, ErrorKind: "members_only"},
			en: []string{"Only subscribers", "twitch.tv/<name of the channel> --members-only keep-private"}, hu: []string{"előfizetői"}, none: []string{"paying members", "retry the job"}},
		{job: domain.Job{URL: twitchVideoURL(1), State: domain.JobBlocked, ErrorKind: "members_only"},
			en: []string{"Only subscribers", "--members-only keep-private"}, hu: []string{"--members-only keep-private"}, none: []string{"retry the job", "add one"}},
		{job: domain.Job{URL: stream, Kind: domain.JobLive, State: domain.JobDownloading, FirstCapturedAt: twitchNow},
			en: []string{"begins at 2026-12-23 14:05 UTC", "is missing"}, hu: []string{"A felvétel kezdete: 2026-12-23 14:05 UTC"}},
		{job: domain.Job{URL: stream, Kind: domain.JobLive, State: domain.JobDone, FirstCapturedAt: twitchNow, Identifier: "twitch-stream-1"},
			en: []string{"Archived:", "begins at 2026-12-23 14:05 UTC"}, hu: []string{"A felvétel kezdete"}},
		{job: domain.Job{URL: stream, Kind: domain.JobLive, State: domain.JobDownloading, FirstCapturedAt: twitchNow, LiveFromStart: true},
			none: []string{"missing"}},
		{job: domain.Job{URL: videoURL, Kind: domain.JobLive, State: domain.JobDownloading, FirstCapturedAt: twitchNow},
			none: []string{"Twitch"}},
	} {
		for lang, want := range map[string][]string{"en": tt.en, "hu": tt.hu} {
			tt.job.ID = "job-1"
			text := bot.completionText(lang, tt.job)
			if tt.job.State == domain.JobDownloading {
				text = bot.progressText(lang, tt.job)
			}
			wantText(t, text, want...)
			checkRendered(t, text)
			if lang == "en" {
				rejectText(t, text, tt.none...)
			}
		}
	}
}

func TestBotWatchesATwitchChannel(t *testing.T) {
	t.Parallel()

	c := newChannelChat(t, func(options *Options) { options.Resolver = twitchResolver() })
	const id = "twitch-examplestreamer"
	answer := c.say(channelOwner, "/channels add "+twitchArchivesURL+" opensource_movies")
	wantAnswer(t, answer, "Watching channel "+id)
	rejectText(t, answer, "test_collection", "max-bytes", "Only new videos")
	wantAnswer(t, c.say(channelOwner, "/channels set "+id+" sections=videos"), "broadcasts, highlights, uploads, clips")
	wantAnswer(t, c.say(channelStranger, "/channels add twitch.tv/another x sections=shorts"), "Egy Twitch-csatorna részei: broadcasts")
	wantAnswer(t, c.say(channelOwner, "/channels set "+id+" max-bytes=1000 collection="+app.TestCollection),
		"updated", "Careful: archive.org deletes", "never while max-bytes is set")
	channel, err := c.store.GetChannel(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.store.SetChannelBackfillCheck(t.Context(), channel, "twitch:oldest", time.Now().Add(-20*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	answer = c.say(channelOwner, "/channels list")
	wantAnswer(t, answer, id, "Next deletion by Twitch: on about "+time.Now().Add(40*24*time.Hour).UTC().Format(time.DateOnly), "max-bytes")
	rejectText(t, answer, "Waiting: 0")
	wantAnswer(t, c.say(channelOwner, "/channels set "+id+" sections=clips"), "updated")
	answer = c.say(channelOwner, "/channels list")
	rejectText(t, answer, "max-bytes") // no streams are watched
}

// Every text of this part exists in every language and has its values.
func TestTwitchTextsAreTranslated(t *testing.T) {
	t.Parallel()

	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]string{}
	for _, name := range []string{"started", "earliest", "latest", "time", "date", "sections", "id", "count", "since", "reason"} {
		args[name] = "x"
	}
	for _, lang := range i18n.Supported() {
		for _, key := range strings.Fields(`bot.preview_kept bot.preview_from_now bot.preview_from_now_since bot.preview_expiring_on
			bot.preview_expiring_between bot.preview_test_collection bot.preview_not_live bot.reason_not_live bot.step_not_live
			bot.reason_live_handed_over bot.step_live_handed_over bot.reason_subscribers_only bot.step_subscribers_only
			bot.live_from_now bot.channel_deletes_on bot.channel_deletes_between bot.channel_sections_twitch bot.channel_skips_streams
			bot.channel_trouble bot.channel_trouble_unknown_channel bot.channel_trouble_no_answer bot.channel_unchecked bot.twitch_channel_unknown
			bot.channel_over_limit bot.preview_from_now_several bot.preview_from_now_several_since bot.waiting_stream
			bot.done_no_chat bot.done_end_missing`) {
			checkRendered(t, bundle.T(lang, key, args))
		}
		for _, count := range []int{1, 5} {
			checkRendered(t, bundle.N(lang, "bot.preview_kept_several", count, nil))
			checkRendered(t, bundle.N(lang, "bot.queued_kept", count, nil))
		}
	}
}
