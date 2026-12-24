//go:build integration

package ytdlp

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/metadata"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// memoryArchive keeps the uploaded files.
type memoryArchive struct {
	ports.Archive
	item  domain.Item
	files map[string]string
}

func (a *memoryArchive) Find(context.Context, domain.Info) (domain.ExistingItem, bool, error) {
	return domain.ExistingItem{}, false, nil
}

func (a *memoryArchive) Upload(_ context.Context, item domain.Item) error {
	a.item = item
	for _, file := range item.Files {
		data, err := os.ReadFile(file.Path)
		if err != nil {
			return err
		}
		a.files[file.Name] = string(data)
	}
	return nil
}

func (a *memoryArchive) UploadWithRetryCharge(ctx context.Context, item domain.Item, _ func(context.Context, int64) error) error {
	return a.Upload(ctx, item)
}

func (a *memoryArchive) Verify(context.Context, domain.Item) error { return nil }

type plainItems struct{}

func (plainItems) Identifier(info domain.Info) string { return metadata.Identifier(info) }
func (plainItems) Metadata(info domain.Info, collection string, custom map[string][]string) domain.Metadata {
	return metadata.Build(info, metadata.BuildOptions{Collection: collection, Custom: custom})
}
func (plainItems) Scrub(raw []byte) ([]byte, error) { return metadata.Scrub(raw) }

type endlessDisk struct{}

func (endlessDisk) Free(string) (uint64, error) { return math.MaxInt64, nil }

func (s *extrasSite) archive(t *testing.T) (app.Result, *memoryArchive) {
	t.Helper()
	return s.archiveWith(t, "/watch/video-1", nil, app.Options{RequirePublicAvailability: true,
		Comments: domain.CommentOptions{Mode: domain.CommentsAll, Limit: 7}, Chat: domain.ChatMessages})
}

// archiveWith archives the page at path, which must succeed.
func (s *extrasSite) archiveWith(t *testing.T, path string, budget ports.DataBudget, opts app.Options) (app.Result, *memoryArchive) {
	t.Helper()
	r := extrasRunner(t)
	store := &memoryArchive{files: map[string]string{}}
	archiver := &app.Archiver{Resolver: r, Downloader: r, Store: store, Disk: endlessDisk{}, Items: plainItems{}, Budget: budget,
		WorkDir: t.TempDir(), Extras: &app.ExtrasPipeline{Fetcher: r, Chat: &livechat.Processor{}, Timeout: time.Minute}}
	rep, err := archiver.ArchiveMany(t.Context(), []string{s.URL + path}, opts)
	if err != nil || len(rep.Results) != 1 || rep.Results[0].Status != app.StatusDone {
		t.Fatalf("ArchiveMany = %+v, %v", rep, err)
	}
	if left, _ := os.ReadDir(archiver.WorkDir); len(left) != 0 {
		t.Errorf("files stay behind: %v", left)
	}
	return rep.Results[0], store
}

// The whole way with the real yt-dlp: look up, download, comments, chat replay,
// scrubbing, pages, upload.
func TestIntegrationExtrasArchive(t *testing.T) {
	site := newExtrasSite(t)
	site.comments, site.chat = 20, 4
	res, store := site.archive(t)
	var names []string
	for name := range store.files {
		names = append(names, name)
	}
	slices.Sort(names)
	if want := []string{"video-1.comments.html", "video-1.info.json", "video-1.live_chat.html", "video-1.live_chat.json", "video-1.mp4"}; !slices.Equal(names, want) {
		t.Fatalf("files = %q", names)
	}
	store.checkComments(t)
	if replay := store.files["video-1.live_chat.html"]; !strings.Contains(replay, "event 4") || strings.Count(store.files["video-1.live_chat.json"], "\n") != 4 {
		t.Errorf("replay = %s", replay)
	}
	if notes := store.item.Metadata["notes"]; len(notes) != 1 || !strings.Contains(notes[0], "7 of about 1200 comments") {
		t.Errorf("notes = %q", notes)
	}
	if len(res.Warnings) != 0 || res.Extras.Comments.Cut != domain.CutLimit || res.Extras.Chat.Lines != 4 {
		t.Errorf("result = %+v, %+v, %v", res.Extras.Comments, res.Extras.Chat, res.Warnings)
	}
}

func (a *memoryArchive) checkComments(t *testing.T) {
	t.Helper()
	var info struct {
		Comments []map[string]any `json:"comments"`
		Count    int              `json:"comment_count"`
	}
	if err := json.Unmarshal([]byte(a.files["video-1.info.json"]), &info); err != nil {
		t.Fatal(err)
	}
	if len(info.Comments) != 7 || info.Count != 1200 {
		t.Errorf("info.json holds %d comments of %d", len(info.Comments), info.Count)
	}
	page := a.files["video-1.comments.html"]
	if !strings.Contains(page, "7 of about 1200 comments") || !strings.Contains(page, "&lt;script&gt;א 😀") || strings.Contains(page, "<script") {
		t.Errorf("page = %s", page)
	}
}

func TestIntegrationExtrasBotCheckKeepsTheVideo(t *testing.T) {
	site := newExtrasSite(t)
	site.comments, site.chat = 20, 4
	site.status["/comments/1"] = http.StatusTooManyRequests
	res, store := site.archive(t)
	if store.files["video-1.mp4"] == "" || res.Extras.Comments == nil || res.Extras.Comments.Count != 3 || res.Extras.Chat != nil {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Warnings) != 2 || site.count("/chat") != 0 {
		t.Errorf("warnings = %v, requests %q", res.Warnings, site.requests)
	}
}

// The link leads to a newer video by the time the comments are fetched.
func TestIntegrationExtrasCommentsOfAnotherVideo(t *testing.T) {
	site := newExtrasSite(t)
	site.comments = 2
	site.latest = func() string {
		if site.count("/media") > 0 {
			return "video-2"
		}
		return "video-1"
	}
	res, store := site.archiveWith(t, "/latest", nil, app.Options{RequirePublicAvailability: true,
		Comments: domain.CommentOptions{Mode: domain.CommentsAll}})
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0].Error(), "another video by now (fakeextras video-2)") {
		t.Errorf("warnings = %v", res.Warnings)
	}
	if store.files["video-1.mp4"] == "" || store.files["video-1.comments.html"] != "" || strings.Contains(store.files["video-1.info.json"], `"comments"`) {
		t.Errorf("files = %d, info.json = %s", len(store.files), store.files["video-1.info.json"])
	}
}

// countingBudget counts what is downloaded.
type countingBudget struct{ downloaded int64 }

func (b *countingBudget) Remaining(context.Context) (int64, bool, error) { return 1 << 40, true, nil }
func (b *countingBudget) Record(_ context.Context, n int64) error        { b.downloaded += n; return nil }
func (b *countingBudget) RecordIfAvailable(context.Context, int64) (bool, error) {
	return true, nil
}

// Only the chat itself counts as downloaded, and not the metadata that yt-dlp is
// given for it.
func TestIntegrationExtrasChatAccounting(t *testing.T) {
	site := newExtrasSite(t)
	site.chat = 4
	var downloaded []int64
	replay := 0
	for _, chat := range []domain.ChatMode{domain.ChatOff, domain.ChatMessages} {
		budget := &countingBudget{}
		_, store := site.archiveWith(t, "/watch/video-1", budget, app.Options{Chat: chat})
		downloaded, replay = append(downloaded, budget.downloaded), len(store.files["video-1.live_chat.json"])
	}
	if replay == 0 || downloaded[1]-downloaded[0] != int64(replay) {
		t.Errorf("downloaded %d bytes with and %d without the chat of %d bytes", downloaded[1], downloaded[0], replay)
	}
}

// A page of the chat without its data looks like the end of the chat, and yt-dlp
// ends normally. The result can only show how far the replay reaches.
func TestIntegrationExtrasChatThatEndsSilently(t *testing.T) {
	site := newExtrasSite(t)
	site.chat, site.chatEnds = 50, 3
	res, _ := site.archiveWith(t, "/watch/video-1", nil, app.Options{Chat: domain.ChatMessages})
	if c := res.Extras.Chat; c == nil || c.Lines != 3 || c.Last != 3*time.Second || c.Length != 90*time.Second || len(res.Warnings) != 0 {
		t.Errorf("chat = %+v, warnings %v", c, res.Warnings)
	}
}
