package bot

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// heldArchive is archive.org with the items of some videos.
type heldArchive struct {
	ports.Archive
	ids  []string
	err  error
	asks int
	// files are those of every item, and hang makes a search last until it is stopped.
	files []string
	hang  bool
}

func (a *heldArchive) item(info domain.Info) (*domain.ExistingItem, error) {
	if a.err != nil || !slices.Contains(a.ids, info.ID) {
		return nil, a.err
	}
	return &domain.ExistingItem{Identifier: "youtube-" + info.ID, URL: "https://archive.org/details/youtube-" + info.ID, HasMedia: true, Files: a.files}, nil
}

func (a *heldArchive) Find(_ context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	a.asks++
	item, err := a.item(info)
	if item == nil {
		return domain.ExistingItem{}, false, err
	}
	return *item, true, err
}

func (a *heldArchive) FindMany(ctx context.Context, infos []domain.Info) ([]ports.ArchiveHit, error) {
	a.asks++
	if a.hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	hits := make([]ports.ArchiveHit, len(infos))
	var err error
	for i, info := range infos {
		hits[i].Item, err = a.item(info)
	}
	return hits, err
}

type plainItems struct{}

func (plainItems) Identifier(info domain.Info) string { return info.Extractor + "-" + info.ID }
func (plainItems) Metadata(info domain.Info, _ string, _ map[string][]string) domain.Metadata {
	return domain.Metadata{"originalurl": {info.WebpageURL}}
}
func (plainItems) Scrub(raw []byte) ([]byte, error) { return raw, nil }

// archivedBot is a bot whose archive holds the videos with these IDs.
func archivedBot(t *testing.T, ids ...string) (*Bot, *fakeTelegramClient, ports.JobStore, *listResolver, *heldArchive) {
	t.Helper()
	bot, client, store := newTestBot(t)
	resolver, archive := &listResolver{}, &heldArchive{ids: ids}
	bot.intake.Resolver = resolver
	bot.intake.Archived = app.ArchivedVideos{Archive: archive, Items: plainItems{}}
	return bot, client, store, resolver, archive
}

func say(t *testing.T, bot *Bot, user int64, text string) {
	t.Helper()
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: user, ChatID: 100, Text: text, LanguageCode: "en"}); err != nil {
		t.Fatal(err)
	}
}

// tapArchive taps the Archive button of a preview.
func tapArchive(t *testing.T, bot *Bot, preview ports.TelegramMessage) {
	t.Helper()
	tap := callbackByPrefix(t, preview, "archive:")
	tap.UserID, tap.ChatID, tap.CallbackID, tap.CallbackMessageID = 1, 100, "tap", 1
	if err := bot.Handle(t.Context(), tap); err != nil {
		t.Fatal(err)
	}
}

func TestBotTellsThatAVideoIsArchivedWithoutAskingItsSite(t *testing.T) {
	bot, client, _, resolver, _ := archivedBot(t, "aaaaaaaaaaa")
	resolver.errs = map[string]error{videoURL: domain.ErrBotCheck} // the site is not to be contacted now
	for user, want := range map[int64]string{1: "already on archive.org", 2: "már fent van az archive.org"} {
		say(t, bot, user, "https://youtu.be/aaaaaaaaaaa")
		message := lastSent(t, client).message
		if !strings.Contains(message.Text, want) || !strings.Contains(message.Text, "https://archive.org/details/youtube-aaaaaaaaaaa") || len(message.Buttons) != 0 {
			t.Errorf("user %d: %+v", user, message)
		}
	}
	if len(resolver.asked) != 0 {
		t.Errorf("the site was asked about %v", resolver.asked)
	}
	// It must not use up one of the previews that a user may have open.
	for range bot.intake.Bounds().Previews + 1 {
		say(t, bot, 1, videoURL)
	}
	if message := lastSent(t, client).message; !strings.Contains(message.Text, "already on archive.org") {
		t.Errorf("after many links: %q", message.Text)
	}
}

func TestBotCountsTheArchivedVideosOfAChannel(t *testing.T) {
	const channel = "https://www.youtube.com/@example/videos"
	bot, client, store, resolver, archive := archivedBot(t, "video000000", "video000002", "video000003")
	resolver.entries = map[string][]ports.Entry{channel: nil}
	for i := range 5 {
		resolver.entries[channel] = append(resolver.entries[channel], ports.Entry{ID: watchURL(i)[len(watchURL(i))-11:], Extractor: "youtube", URL: watchURL(i)})
	}
	say(t, bot, 1, channel)
	preview := lastSent(t, client).message
	if !strings.Contains(preview.Text, "3 of the 5 videos are already on archive.org") || !strings.Contains(preview.Text, "Videos: 5") {
		t.Fatalf("preview = %q", preview.Text)
	}
	if archive.asks != 1 || !slices.Equal(resolver.asked, []string{watchURL(1)}) {
		t.Errorf("%d questions to archive.org, the site was asked about %v", archive.asks, resolver.asked)
	}
	tapArchive(t, bot, preview)
	if jobs := len(storedJobs(t, store)); jobs != 2 {
		t.Errorf("%d jobs, want 2", jobs)
	}
	reply := lastEdit(t, client).message.Text
	if !strings.Contains(reply, "Queued 2 video job(s)") || !strings.Contains(reply, "3 videos were skipped") {
		t.Errorf("reply = %q", reply)
	}

	// Nothing is left to do.
	archive.ids = append(archive.ids, "video000001", "video000004")
	bot, client, _, resolver, _ = archivedBot(t, archive.ids...)
	resolver.entries = map[string][]ports.Entry{channel: {{ID: "video000001", Extractor: "youtube", URL: watchURL(1)}, {ID: "video000004", Extractor: "youtube", URL: watchURL(4)}}}
	say(t, bot, 1, channel)
	if message := lastSent(t, client).message; !strings.Contains(message.Text, "All 2 videos are already on archive.org") || len(message.Buttons) != 0 || len(resolver.asked) != 0 {
		t.Errorf("everything is archived: %+v, asked %v", message, resolver.asked)
	}
}

// The archived videos do not count towards the limit of one link, and a refusal
// names them.
func TestBotLimitsOnlyTheVideosThatAreLeft(t *testing.T) {
	const channel = "https://www.youtube.com/@example/videos"
	listing := make([]ports.Entry, 6)
	for i := range listing {
		listing[i] = ports.Entry{ID: watchURL(i)[len(watchURL(i))-11:], Extractor: "youtube", URL: watchURL(i)}
	}
	bot, client, _, resolver, _ := archivedBot(t, listing[0].ID, listing[1].ID)
	bot.intake.Limits.EntriesPerLink = 4
	resolver.entries = map[string][]ports.Entry{channel: listing}
	say(t, bot, 1, channel)
	if message := lastSent(t, client).message; !strings.Contains(message.Text, "2 of the 6 videos") || len(message.Buttons) == 0 {
		t.Errorf("four are left of six: %q", message.Text)
	}
	bot.intake.Limits.EntriesPerLink = 3
	say(t, bot, 1, channel)
	if message := lastSent(t, client).message; !strings.Contains(message.Text, "leads to 6 videos. 2 of them are already on archive.org, but the other 4") {
		t.Errorf("refusal = %q", message.Text)
	}
	bot, client, _, resolver, _ = archivedBot(t)
	bot.intake.Limits.EntriesPerLink, resolver.entries = 3, map[string][]ports.Entry{channel: listing}
	say(t, bot, 1, channel)
	if message := lastSent(t, client).message; !strings.Contains(message.Text, "too many videos; at most 3") {
		t.Errorf("refusal without archived videos = %q", message.Text)
	}
}

func TestBotSkipsTheArchivedVideosOfAList(t *testing.T) {
	bot, client, store, resolver, archive := archivedBot(t, "video000001", "video000003")
	resolver.errs = map[string]error{watchURL(2): domain.ErrBotCheck}
	sendFile(t, bot, client, strings.Join([]string{watchURL(0), watchURL(1), watchURL(2), watchURL(3), watchURL(4)}, "\n"))
	edited := lastEdit(t, client).message
	if !strings.Contains(edited.Text, "Links accepted: 5 of 5") || !strings.Contains(edited.Text, "2 of the 5 videos are already on archive.org") {
		t.Fatalf("preview = %q", edited.Text)
	}
	// The bot check stops the site for the last link; the archived one is known.
	if archive.asks != 1 || !slices.Equal(resolver.asked, []string{watchURL(0), watchURL(2)}) {
		t.Errorf("%d questions to archive.org, the site was asked about %v", archive.asks, resolver.asked)
	}
	if !strings.Contains(edited.Text, "asked for a bot check") {
		t.Errorf("nothing about the pause: %q", edited.Text)
	}
	tapArchive(t, bot, edited)
	if jobs := len(storedJobs(t, store)); jobs != 3 {
		t.Errorf("%d jobs, want 3: two of them wait for the site", jobs)
	}

	bot, client, _, _, _ = archivedBot(t, "video000001", "video000003")
	sendFile(t, bot, client, watchURL(1)+"\n"+watchURL(3))
	if message := lastEdit(t, client).message; !strings.Contains(message.Text, "All 2 videos are already on archive.org") || len(message.Buttons) != 0 {
		t.Errorf("a list of archived videos: %+v", message)
	}
}

// Without an answer the preview is as good as before, and it says so.
func TestBotPreviewWithoutAnAnswerOfTheArchive(t *testing.T) {
	bot, client, _, resolver, archive := archivedBot(t)
	archive.err = errors.New("archive.org is down")
	const channel = "https://www.youtube.com/@example/videos"
	resolver.entries = map[string][]ports.Entry{channel: {
		{ID: "video000000", Extractor: "youtube", URL: watchURL(0)}, {ID: "video000001", Extractor: "youtube", URL: watchURL(1)}}}
	say(t, bot, 1, channel)
	if message := lastSent(t, client).message; !strings.Contains(message.Text, "did not answer for every video") || len(message.Buttons) == 0 {
		t.Errorf("preview = %+v", message)
	}
	say(t, bot, 1, videoURL)
	if message := lastSent(t, client).message; len(message.Buttons) == 0 {
		t.Errorf("one link: %+v", message)
	}
}

// Its job may just be sending the files, so the user gets to see the job.
func TestBotShowsTheUnfinishedJobOfAnArchivedVideo(t *testing.T) {
	bot, client, store, _, _ := archivedBot(t, "aaaaaaaaaaa")
	job, err := store.Enqueue(t.Context(), domain.Job{URL: videoURL, UserID: 1, ChatID: 100, NotBefore: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	say(t, bot, 1, videoURL)
	preview := lastSent(t, client).message
	if len(preview.Buttons) == 0 {
		t.Fatalf("preview = %+v", preview)
	}
	tapArchive(t, bot, preview)
	if reply := lastEdit(t, client).message.Text; !strings.Contains(reply, job.ID) {
		t.Errorf("reply = %q", reply)
	}
}
