package wire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/twitchchat"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const pastBroadcast = `{"id":"v2960555530","display_id":"v2960555530","title":"Invented title","extractor":"twitch:vod","extractor_key":"TwitchVod",` +
	`"webpage_url":"https://www.twitch.tv/videos/2960555530","live_status":"was_live","was_live":true,"duration":5436,"timestamp":1797447320,` +
	`"upload_date":"20261216","uploader":"ExampleStreamer","uploader_id":"examplestreamer","filesize":5}`

// otherExtras notes what yt-dlp is asked for.
type otherExtras struct {
	ports.ExtrasFetcher
	asked *[]string
}

func (o otherExtras) ChatReplay(_ context.Context, request ports.ChatReplayRequest) (string, error) {
	*o.asked = append(*o.asked, request.Info.Extractor)
	return "", errors.New("asked yt-dlp")
}

func TestOnlyTwitchVideosAskTwitch(t *testing.T) {
	requests := 0
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		_, _ = io.WriteString(w, `[{"data":{"video":{"comments":{"edges":[],"pageInfo":{"hasNextPage":false}}}}}]`)
	}))
	t.Cleanup(site.Close)
	var asked []string
	fetcher := withTwitchChat(otherExtras{asked: &asked}, twitchchat.Options{Endpoint: site.URL})
	for _, extractor := range []string{"youtube", "twitch:clips", "twitch:vod"} {
		_, err := fetcher.ChatReplay(t.Context(), ports.ChatReplayRequest{Info: domain.Info{ID: "v1", Extractor: extractor}, Dir: t.TempDir()})
		if (err == nil) != (extractor == "twitch:vod") {
			t.Errorf("%s: %v", extractor, err)
		}
	}
	if requests != 1 || !slices.Equal(asked, []string{"youtube", "twitch:clips"}) {
		t.Errorf("%d requests to Twitch, yt-dlp asked for %q", requests, asked)
	}
}

// The core explains these errors to the user, so it has to recognise them. The
// text stays as it was.
func TestTwitchChatErrorsKeepTheirMeaning(t *testing.T) {
	for from, to := range map[error]error{
		twitchchat.ErrGone: app.ErrChatGone, twitchchat.ErrRefused: app.ErrChatRefused, twitchchat.ErrGap: app.ErrChatGap,
		twitchchat.ErrBusy: app.ErrChatBusy, context.DeadlineExceeded: context.DeadlineExceeded,
	} {
		cause := fmt.Errorf("%w: details", from)
		if got := twitchChatError(cause); !errors.Is(got, to) || !errors.Is(got, from) || got.Error() != cause.Error() {
			t.Errorf("%v became %v", cause, got)
		}
	}
	if twitchChatError(nil) != nil {
		t.Error("no error became one")
	}
	site := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(site.Close)
	_, err := withTwitchChat(nil, twitchchat.Options{Endpoint: site.URL}).ChatReplay(t.Context(),
		ports.ChatReplayRequest{Info: domain.Info{ID: "v1", Extractor: "twitch:vod"}, Dir: t.TempDir()})
	if !errors.Is(err, app.ErrChatRefused) {
		t.Errorf("a refusal of the site became %v", err)
	}
}

// Whoever needs a proxy to reach Twitch needs it for the chat, too.
func TestTwitchChatUsesTheProxy(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	var asked []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.Host)
		w.WriteHeader(http.StatusBadGateway)
		stop() // instead of waiting for the repetitions
	}))
	t.Cleanup(proxy.Close)
	cfg := config.Default()
	cfg.Proxy = strings.Replace(proxy.URL, "http://", "http://user:s3cret@", 1)
	extras, err := (&wiring{}).extras(cfg, config.Paths{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	info, err := domain.ParseInfo([]byte(pastBroadcast))
	if err != nil {
		t.Fatal(err)
	}
	path, err := extras.Fetcher.ChatReplay(ctx, ports.ChatReplayRequest{Info: info, Dir: t.TempDir()})
	if err == nil || path != "" || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("%q, %v", path, err)
	}
	if !slices.Equal(asked, []string{"CONNECT gql.twitch.tv:443"}) {
		t.Errorf("the proxy was asked for %q", asked)
	}
}

// memoryItem is an archive that keeps one item.
type memoryItem struct {
	ports.Archive
	item  domain.Item
	files map[string]string
}

func (a *memoryItem) Find(context.Context, domain.Info) (domain.ExistingItem, bool, error) {
	return domain.ExistingItem{}, false, nil
}

func (a *memoryItem) UploadWithRetryCharge(ctx context.Context, item domain.Item, _ func(context.Context, int64) error) error {
	return a.Upload(ctx, item)
}

func (a *memoryItem) Upload(_ context.Context, item domain.Item) error {
	a.item, a.files = item, map[string]string{}
	for _, file := range item.Files {
		data, err := os.ReadFile(file.Path)
		if err != nil {
			return err
		}
		a.files[file.Name] = string(data)
	}
	return nil
}

func (a *memoryItem) Verify(context.Context, domain.Item) error { return nil }

// broadcastDownload stands for yt-dlp and one past broadcast.
type broadcastDownload struct{}

func (broadcastDownload) Entries(context.Context, string, domain.FetchOptions) ([]ports.Entry, error) {
	return []ports.Entry{{ID: "v2960555530", Extractor: "twitch:vod", URL: "https://www.twitch.tv/videos/2960555530"}}, nil
}

func (broadcastDownload) Probe(context.Context, string, domain.FetchOptions) (domain.Info, error) {
	return domain.ParseInfo([]byte(pastBroadcast))
}

func (d broadcastDownload) Download(ctx context.Context, url, dir string, opts domain.FetchOptions) (ports.Download, error) {
	info, err := d.Probe(ctx, url, opts)
	download := ports.Download{Info: info}
	for name, content := range map[string]string{"v2960555530.mp4": "video", "v2960555530.info.json": pastBroadcast} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return download, err
		}
		download.Files = append(download.Files, domain.File{Name: name, Path: path, Size: int64(len(content))})
	}
	return download, err
}

type bigDisk struct{}

func (bigDisk) Free(string) (uint64, error) { return 1 << 40, nil }

// smallBudget has room for the video and little else.
type smallBudget struct{ left int64 }

func (b *smallBudget) Remaining(context.Context) (int64, bool, error) { return b.left, true, nil }
func (b *smallBudget) Record(_ context.Context, n int64) error        { b.left -= n; return nil }
func (b *smallBudget) RecordIfAvailable(_ context.Context, n int64) (bool, error) {
	b.left -= n
	return true, nil
}

// chatServer sends pages of 59 messages, two per second, up to the last one.
func chatServer(t *testing.T, messages int) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var batch []struct{ Variables struct{ Cursor string } }
		if err := json.NewDecoder(r.Body).Decode(&batch); err != nil || len(batch) != 1 {
			t.Errorf("request: %v", err)
			return
		}
		first := 0
		if cursor := batch[0].Variables.Cursor; cursor != "" {
			_, _ = fmt.Sscanf(cursor, "c%d", &first)
			first++
		}
		var edges []string
		for n := first; n < min(first+59, messages); n++ {
			edges = append(edges, fmt.Sprintf(`{"cursor":"c%d","node":{"id":"m%d","commenter":{"login":"viewer_%d","displayName":"Viewer_%d"},"contentOffsetSeconds":%d,`+
				`"message":{"fragments":[{"text":"message %d <b> ","emote":null},{"text":"Kappa","emote":{"emoteID":"25"}}],"userBadges":[]}}}`, n, n, n%9, n%9, n/2, n))
		}
		_, _ = fmt.Fprintf(w, `[{"data":{"video":{"comments":{"edges":[%s],"pageInfo":{"hasNextPage":%t}}}}}]`, strings.Join(edges, ","), first+59 < messages)
	}))
	t.Cleanup(server.Close)
	return server
}

func archiveBroadcast(t *testing.T, messages int, budget ports.DataBudget) (app.Result, *memoryItem) {
	t.Helper()
	store := &memoryItem{}
	var asked []string
	archiver := &app.Archiver{Resolver: broadcastDownload{}, Downloader: broadcastDownload{}, Store: store, Disk: bigDisk{}, Budget: budget,
		Items: items{now: time.Now}, WorkDir: t.TempDir(), Extras: &app.ExtrasPipeline{Chat: &livechat.Processor{},
			Fetcher: withTwitchChat(otherExtras{asked: &asked}, twitchchat.Options{Endpoint: chatServer(t, messages).URL,
				Wait: func(ctx context.Context, _ time.Duration) error { return ctx.Err() }})}}
	report, err := archiver.ArchiveMany(t.Context(), []string{"https://www.twitch.tv/videos/2960555530"},
		app.Options{Collection: "opensource_movies", Chat: domain.ChatMessages, Comments: domain.CommentOptions{Mode: domain.CommentsAll}})
	if err != nil || len(report.Results) != 1 || report.Results[0].Status != app.StatusDone {
		t.Fatalf("ArchiveMany = %+v, %v", report, err)
	}
	if left, _ := os.ReadDir(archiver.WorkDir); len(left) != 0 || len(asked) != 0 {
		t.Errorf("left behind: %v; yt-dlp was asked for %q", left, asked)
	}
	return report.Results[0], store
}

// The whole way of one past broadcast: chat in pages, raw file, page, item.
func TestPastBroadcastWithItsChat(t *testing.T) {
	const messages = 1_000
	result, store := archiveBroadcast(t, messages, nil)
	names := slices.Sorted(maps.Keys(store.files))
	if want := []string{"v2960555530.info.json", "v2960555530.live_chat.html", "v2960555530.live_chat.json", "v2960555530.mp4"}; !slices.Equal(names, want) {
		t.Fatalf("files = %q", names)
	}
	if store.item.Identifier != "twitch-vod-v2960555530" || len(result.Warnings) != 0 || store.item.Metadata["notes"] != nil {
		t.Errorf("item %s, warnings %v, notes %q", store.item.Identifier, result.Warnings, store.item.Metadata["notes"])
	}
	page := store.files["v2960555530.live_chat.html"]
	if strings.Count(store.files["v2960555530.live_chat.json"], "\n") != messages || strings.Count(page, "<li>") != messages ||
		!strings.Contains(page, `<time>0:08:19</time>`) || !strings.Contains(page, "message 999 &lt;b&gt; Kappa") {
		t.Error("the page does not show the chat")
	}
	if chat := result.Extras.Chat; chat == nil || chat.Lines != messages || chat.Last != 499*time.Second || chat.Incomplete || !chat.Page {
		t.Errorf("chat = %+v", chat)
	}
}

// A chat that outgrows its room is cut, and the video is archived all the same.
func TestPastBroadcastWithTooLittleRoomForItsChat(t *testing.T) {
	result, store := archiveBroadcast(t, 10_000_000, &smallBudget{left: 6_000_000})
	chat := result.Extras.Chat
	raw := store.files["v2960555530.live_chat.json"]
	if store.files["v2960555530.mp4"] == "" || chat == nil || !chat.Incomplete || chat.Lines == 0 || !strings.HasSuffix(raw, "}\n") {
		t.Fatalf("files = %q, chat = %+v", slices.Sorted(maps.Keys(store.files)), chat)
	}
	var warning *app.ExtraWarning
	if len(result.Warnings) == 0 || !errors.As(result.Warnings[0], &warning) || warning.Reason() != "data_cap" || warning.Gap != app.GapPart {
		t.Errorf("warnings = %v", result.Warnings)
	}
	if notes := store.item.Metadata["notes"]; len(notes) != 1 || !strings.Contains(notes[0], "not complete") {
		t.Errorf("notes = %q", notes)
	}
	t.Logf("%d messages in %d bytes were kept: %v", chat.Lines, len(raw), result.Warnings)
}
