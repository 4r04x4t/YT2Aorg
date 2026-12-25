package bot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// listResolver answers every video and page from a table; everything else is an
// ordinary video of 1000 bytes.
type listResolver struct {
	entries map[string][]ports.Entry
	errs    map[string]error
	infos   map[string]domain.Info
	delay   func(ctx context.Context) error
	asked   []string
}

func (r *listResolver) Entries(_ context.Context, url string, _ domain.FetchOptions) ([]ports.Entry, error) {
	if entries, ok := r.entries[url]; ok {
		return entries, nil
	}
	return []ports.Entry{{ID: "x", URL: url}}, nil
}

func (r *listResolver) Probe(ctx context.Context, url string, _ domain.FetchOptions) (domain.Info, error) {
	r.asked = append(r.asked, url)
	if r.delay != nil {
		if err := r.delay(ctx); err != nil {
			return domain.Info{}, err
		}
	}
	if err := r.errs[url]; err != nil {
		return domain.Info{}, err
	}
	if info, ok := r.infos[url]; ok {
		return info, nil
	}
	return domain.Info{ID: "x", Extractor: "x", WebpageURL: url, Title: "T", Filesize: 1000}, nil
}

func watchURL(i int) string { return fmt.Sprintf("https://www.youtube.com/watch?v=video%06d", i) }

// sendFile uploads text as links.txt.
func sendFile(t *testing.T, bot *Bot, client *fakeTelegramClient, text string) {
	t.Helper()
	client.mu.Lock()
	client.download = []byte(text)
	client.mu.Unlock()
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{
		UserID: 1, ChatID: 100, LanguageCode: "en",
		Document: &ports.TelegramDocument{ID: "doc", Name: "links.txt", Size: int64(len(text))},
	}); err != nil {
		t.Fatal(err)
	}
}

func allReplies(client *fakeTelegramClient) string {
	sent, edited, _ := client.snapshot()
	return strings.Join(append(messageTexts(sent), messageTexts(edited)...), "\n")
}

func TestLongListIsArchivedWithOneTap(t *testing.T) {
	t.Parallel()

	var file strings.Builder
	file.WriteString("\ufeff# my list\r\n")
	for i := range 60 {
		file.WriteString(watchURL(i) + "\r\n")
	}
	file.WriteString(watchURL(1) + "\n\nnot a link\n")
	bot, client, store := telegramBotWithLimits(t, &listResolver{}, nil)
	sendFile(t, bot, client, file.String())

	preview := lastEdit(t, client)
	wantText(t, preview.message.Text, "Links accepted: 50 of 61", "Videos: 50", "Size: 50 kB")
	report := lastSent(t, client).message.Text
	wantText(t, report, "Not accepted: 11", "at most 50 links", watchURL(55), "not a link", "not a link I can read")
	tap(t, bot, preview, "archive:")
	wantText(t, lastEdit(t, client).message.Text, "Queued 50 video job(s).")
	jobs := storedJobs(t, store)
	if len(jobs) != 50 {
		t.Fatalf("one tap queued %d jobs, want 50", len(jobs))
	}
	if !slices.ContainsFunc(jobs, func(job domain.Job) bool { return job.URL == watchURL(0) }) {
		t.Error("the link after the byte order mark was lost")
	}
}

func TestListPreviewWarnsAboutItsVideos(t *testing.T) {
	t.Parallel()

	infos := map[string]domain.Info{}
	for i, video := range []domain.Info{
		{Availability: "private"}, {Availability: "subscriber_only"}, {Availability: "needs_auth"},
		{Availability: "public", LiveStatus: "post_live"}, {Availability: "public", LiveStatus: "post_live"},
		{Availability: "public", LiveStatus: "is_live"}, {Availability: "public"}, {},
	} {
		video.ID, video.Extractor, video.WebpageURL = "x", "x", watchURL(i)
		infos[watchURL(i)] = video
	}
	list := func(videos ...int) string {
		var links []string
		for _, i := range videos {
			links = append(links, watchURL(i))
		}
		return strings.Join(links, "\n")
	}
	for _, test := range []struct {
		lang, file string
		want       []string
		never      []string
	}{
		{"en", list(0, 1, 2, 3, 4, 5, 6), []string{
			"3 of the checked videos are not open to everybody", "2 of the videos are streams that have just ended",
			"One of the videos is a live or scheduled stream",
		}, nil},
		{"en", list(0, 3, 6), []string{
			"One of the checked videos is not open to everybody", "One of the videos is a stream that has just ended",
		}, []string{"recorded live"}},
		{"en", list(5, 6), []string{"recorded live"}, []string{"everybody", "just ended"}},
		{"en", list(6, 7), []string{"Links accepted: 2 of 2"}, []string{"everybody"}}, // most sites do not say
		{"hu", list(0, 1, 2, 3, 4), []string{"közül 3 nem mindenki számára nyitott", "közül 2 olyan adás"}, nil},
		{"hu", list(0, 3), []string{"közül egy nem mindenki számára nyitott", "közül egy olyan adás"}, nil},
	} {
		bot, client, _ := telegramBotWithLimits(t, &listResolver{infos: infos}, func(options *Options) {
			options.Users[0].Language = test.lang
		})
		sendFile(t, bot, client, test.file)
		text := lastEdit(t, client).message.Text
		wantText(t, text, test.want...)
		rejectText(t, text, test.never...)
		checkRendered(t, text)
	}
}

// Once a site asked for a bot check, more requests only make it worse. The videos can
// be archived all the same: their jobs wait for the site.
func TestBotCheckStopsFurtherLookups(t *testing.T) {
	t.Parallel()

	const other = "https://other.example.test/video"
	links := []string{watchURL(1), watchURL(2), other, watchURL(3)}
	previews := map[string]int{"message": 4, "file": 1}
	for name, open := range map[string]func(*testing.T, *Bot, *fakeTelegramClient){
		"message": func(t *testing.T, bot *Bot, _ *fakeTelegramClient) { send(t, bot, 1, strings.Join(links, " ")) },
		"file": func(t *testing.T, bot *Bot, client *fakeTelegramClient) {
			sendFile(t, bot, client, strings.Join(links, "\n"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resolver := &listResolver{errs: map[string]error{watchURL(1): domain.ErrBotCheck}}
			bot, client, store := telegramBotWithLimits(t, resolver, nil)
			open(t, bot, client)
			if want := []string{watchURL(1), other}; !slices.Equal(resolver.asked, want) {
				t.Errorf("looked up %v, want %v", resolver.asked, want)
			}
			if open := openPreviews(t, bot, 1); open != previews[name] {
				t.Errorf("open previews = %d, want %d", open, previews[name])
			}
			shown := lastSent(t, client)
			if name == "file" {
				shown = lastEdit(t, client)
				wantText(t, shown.message.Text, "Links accepted: 4 of 4")
			}
			wantText(t, shown.message.Text, "youtube.com asked for a bot check", "does not contact it before", "starts by itself")
			tap(t, bot, shown, "archive:")
			jobs := storedJobs(t, store)
			if want := map[string]int{"message": 1, "file": 4}[name]; len(jobs) != want || jobs[0].State != domain.JobQueued {
				t.Errorf("jobs = %+v, want %d that wait", jobs, want)
			}
			// A channel cannot be read meanwhile.
			send(t, bot, 1, "https://www.youtube.com/@example/videos")
			wantText(t, lastSent(t, client).message.Text, "Not accepted: 1", "A channel or list cannot be read until then", "UTC (in 1 h")
			if len(resolver.asked) != 2 {
				t.Errorf("looked up %v during the pause", resolver.asked)
			}
		})
	}
}

func TestPlainTextInAFileIsNotLookedUp(t *testing.T) {
	t.Parallel()

	resolver := &listResolver{}
	bot, client, _ := telegramBotWithLimits(t, resolver, nil)
	plain := []string{"Information about these talks", "Description", "jNQXAC9IVRw", "e.g. my favourites", "The end."}
	sendFile(t, bot, client, strings.Join(append(plain, "vimeo.com/76979871 a talk", "example.test", watchURL(1)), "\n"))
	want := []string{"https://vimeo.com/76979871", "https://example.test", watchURL(1)}
	if !slices.Equal(resolver.asked, want) {
		t.Errorf("looked up %v, want %v", resolver.asked, want)
	}
	report := lastSent(t, client).message.Text
	wantText(t, report, append(plain, "Not accepted: 5", "not a link I can read")...)
}

func TestListTellsWhyLinksWereRefused(t *testing.T) {
	t.Parallel()

	const (
		blocked  = "https://blocked.example.test/"
		playlist = "https://www.youtube.com/playlist?list=PLaaaaaaaaaaaaaaaa"
		big      = "https://www.youtube.com/playlist?list=PLbbbbbbbbbbbbbbbb"
	)
	live := domain.Info{ID: "x", Extractor: "x", WebpageURL: watchURL(9), LiveStatus: "is_live"}
	resolver := &listResolver{
		entries: map[string][]ports.Entry{
			playlist: {{ID: "a", URL: "https://www.youtube.com/shorts/video000020"}, {ID: "b", URL: watchURL(21)}},
			big:      {{ID: "a", URL: watchURL(30)}, {ID: "b", URL: watchURL(31)}, {ID: "c", URL: watchURL(32)}},
		},
		errs: map[string]error{
			watchURL(1):   domain.ErrUnavailable,
			watchURL(2):   domain.ErrMembersOnly,
			watchURL(3):   domain.ErrAgeRestricted,
			watchURL(4):   errors.New("crash with /home/secret"),
			blocked + "1": domain.ErrBotCheck,
		},
		infos: map[string]domain.Info{watchURL(9): live},
	}
	bot, client, store := telegramBotWithLimits(t, resolver, func(options *Options) { options.MaxEntriesPerLink = 2 })
	sendFile(t, bot, client, strings.Join([]string{
		watchURL(1), watchURL(2), watchURL(3), watchURL(4), blocked + "1", "blocked.example.test/2",
		"youtu.be/video000005", playlist, big, watchURL(9), watchURL(20), "ftp://example.test/x",
	}, "\n"))

	preview := lastEdit(t, client)
	wantText(t, preview.message.Text, "Links accepted: 5 of 12", "Videos: 5", "Size: -", "recorded live", "asked for a bot check")
	report := lastSent(t, client).message.Text
	wantText(t, report,
		"Not accepted: 7", "removed, is private", "only to certain accounts", "age-restricted", "returned no video",
		"bot check", "at most 2 are allowed", "not a link I can read", blocked+"2")
	rejectText(t, report, "secret", playlist)
	for _, url := range resolver.asked {
		if url == blocked+"2" {
			t.Error("the list kept asking a site that wants a bot check")
		}
	}
	tap(t, bot, preview, "archive:")
	wantText(t, lastEdit(t, client).message.Text, "Queued 4 video job(s).", "Queued 1 live recording(s).")
	kinds := map[string]domain.JobKind{}
	for _, job := range storedJobs(t, store) {
		kinds[job.URL] = job.Kind
	}
	if len(kinds) != 5 || kinds[watchURL(9)] != domain.JobLive || kinds[watchURL(5)] != domain.JobVideo {
		t.Errorf("jobs = %v", kinds)
	}
}

func TestListWithoutUsableLinks(t *testing.T) {
	t.Parallel()

	resolver := &listResolver{errs: map[string]error{watchURL(1): domain.ErrUnavailable, watchURL(2): domain.ErrUnavailable}}
	bot, client, _ := telegramBotWithLimits(t, resolver, nil)
	sendFile(t, bot, client, watchURL(1)+"\n"+watchURL(2))
	edit := lastEdit(t, client)
	wantText(t, edit.message.Text, "None of these links")
	if len(edit.message.Buttons) != 0 {
		t.Error("an empty list has buttons")
	}
	wantText(t, lastSent(t, client).message.Text, "Not accepted: 2")

	sendFile(t, bot, client, "\ufeff\r\n# only a comment\r\n")
	wantText(t, lastSent(t, client).message.Text, "contains no links")
	if open := openPreviews(t, bot, 1); open != 0 {
		t.Errorf("refused lists still use up previews: %d", open)
	}
}

func TestListRespectsTheLimits(t *testing.T) {
	t.Parallel()

	three := watchURL(1) + "\n" + watchURL(2) + "\n" + watchURL(3)

	t.Run("queue", func(t *testing.T) {
		t.Parallel()
		bot, client, store := telegramBotWithLimits(t, &listResolver{}, func(options *Options) { options.MaxQueuedJobs = 2 })
		sendFile(t, bot, client, three)
		tap(t, bot, lastEdit(t, client), "archive:")
		wantText(t, lastEdit(t, client).message.Text, "Queued 2 video job(s).", "One video did not fit", "limit of 2")
		if jobs := storedJobs(t, store); len(jobs) != 2 {
			t.Errorf("queued %d jobs with a limit of 2", len(jobs))
		}
	})

	t.Run("collection", func(t *testing.T) {
		t.Parallel()
		bot, client, store := telegramBotWithLimits(t, &listResolver{}, func(options *Options) {
			options.DefaultOptions.Collection = ""
		})
		sendFile(t, bot, client, three)
		preview := lastEdit(t, client)
		wantText(t, preview.message.Text, "Collection: not set; required")
		tap(t, bot, preview, "archive:")
		wantText(t, lastSent(t, client).message.Text, "need a collection")
		tap(t, bot, preview, "collection:")
		send(t, bot, 1, "my_collection")
		preview = lastEdit(t, client)
		wantText(t, preview.message.Text, "List preview", "my_collection")
		tap(t, bot, preview, "archive:")
		if jobs := storedJobs(t, store); len(jobs) != 3 || jobs[0].Options.Collection != "my_collection" {
			t.Errorf("jobs = %+v", jobs)
		}
	})

	t.Run("previews", func(t *testing.T) {
		t.Parallel()
		bot, client, _ := telegramBotWithLimits(t, &listResolver{}, func(options *Options) { options.MaxPendingPreviews = 1 })
		send(t, bot, 1, videoURL)
		sendFile(t, bot, client, three)
		wantText(t, lastSent(t, client).message.Text, "too many pending previews")
	})

	t.Run("time", func(t *testing.T) {
		t.Parallel()
		resolver := &listResolver{delay: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}}
		bot, client, _ := telegramBotWithLimits(t, resolver, func(options *Options) {
			options.ResolveTimeout = time.Millisecond
		})
		var file strings.Builder
		for i := range 50 {
			file.WriteString(watchURL(i) + "\n")
		}
		sendFile(t, bot, client, file.String())
		wantText(t, lastSent(t, client).message.Text, "Not accepted: 50", "timed out", "... and 30 more.")
	})
}

func TestListStopsWithTheServer(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	resolver := &listResolver{delay: func(ctx context.Context) error {
		cancel()
		<-ctx.Done()
		return ctx.Err()
	}}
	bot, client, _ := telegramBotWithLimits(t, resolver, nil)
	client.download = []byte(watchURL(1) + "\n" + watchURL(2))
	err := bot.Handle(ctx, ports.TelegramUpdate{
		UserID: 1, ChatID: 100, Document: &ports.TelegramDocument{ID: "doc", Name: "links.txt"},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancelled", err)
	}
	wantText(t, lastEdit(t, client).message.Text, "server was stopped", "Send the list again")
	if len(resolver.asked) != 1 {
		t.Errorf("looked up %d links after the stop", len(resolver.asked))
	}
}

func TestMessagesAlwaysGetAnAnswer(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name, text string
		want       []string
	}{
		{"no link", "hello, see file.name", []string{"found no link"}},
		{"nothing", "", []string{"found no link"}},
		{"known host without scheme", "please keep youtu.be/aaaaaaaaaaa.", []string{"Archive preview"}},
		{"capital scheme", "Https://youtu.be/aaaaaaaaaaa", []string{"Archive preview"}},
		{"broken link", "https://youtu.be/short", []string{"Not accepted: 1", "https://youtu.be/short", "not a link I can read"}},
		{"good and broken", videoURL + " https://youtu.be/short", []string{"Archive preview", "Not accepted: 1"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			bot, client, _ := newTestBot(t)
			send(t, bot, 1, test.text)
			wantText(t, allReplies(client), test.want...)
		})
	}
}

func TestMessageWithManyLinks(t *testing.T) {
	t.Parallel()

	links := func(n int) string {
		var text []string
		for i := range n {
			text = append(text, watchURL(i))
		}
		return strings.Join(text, " ")
	}

	t.Run("more than the previews become one list", func(t *testing.T) {
		t.Parallel()
		bot, client, store := telegramBotWithLimits(t, &listResolver{}, nil)
		send(t, bot, 1, links(bot.intake.Bounds().Previews+1))
		preview := lastEdit(t, client)
		wantText(t, preview.message.Text, "Links accepted: 6 of 6")
		tap(t, bot, preview, "archive:")
		if jobs := storedJobs(t, store); len(jobs) != 6 {
			t.Errorf("queued %d jobs, want 6", len(jobs))
		}
	})

	t.Run("links without a free preview are named once", func(t *testing.T) {
		t.Parallel()
		bot, client, _ := telegramBotWithLimits(t, &listResolver{}, nil)
		send(t, bot, 1, links(4))
		send(t, bot, 1, watchURL(10)+" "+watchURL(11)+" "+watchURL(12))
		sent, _, _ := client.snapshot()
		if len(sent) != 6 {
			t.Fatalf("sent %d messages, want 5 previews and one report", len(sent))
		}
		wantText(t, sent[5].message.Text, "Not accepted: 2", watchURL(11), watchURL(12), "pending previews")
	})
}

func TestNextLinkAfterAnAbandonedCollectionPrompt(t *testing.T) {
	t.Parallel()

	for _, prefix := range []string{"cancel:", "archive:"} {
		bot, client, _ := newTestBot(t)
		send(t, bot, 1, videoURL)
		preview := lastSent(t, client)
		tap(t, bot, preview, "collection:")
		tap(t, bot, preview, prefix)
		send(t, bot, 1, video2URL)
		wantText(t, lastSent(t, client).message.Text, "Second title")
	}
}

func TestPreviewShowsWhenTheMessageCannotBeEdited(t *testing.T) {
	t.Parallel()

	bot, client, store := telegramBotWithLimits(t, &listResolver{}, nil)
	client.editErr = errors.New("edit failed")
	sendFile(t, bot, client, watchURL(1)+"\n"+watchURL(2))
	preview := lastSent(t, client)
	wantText(t, preview.message.Text, "List preview")
	tap(t, bot, preview, "archive:")
	wantText(t, lastSent(t, client).message.Text, "Queued 2")
	if jobs := storedJobs(t, store); len(jobs) != 2 {
		t.Errorf("queued %d jobs", len(jobs))
	}
}
