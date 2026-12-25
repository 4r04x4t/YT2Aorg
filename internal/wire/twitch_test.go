package wire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/twitchchat"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/ytdlp"
	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

const (
	vodURL    = "https://www.twitch.tv/videos/2966000003"
	streamURL = "https://www.twitch.tv/example_streamer?stream=316000000001"
)

// The parts of the program ask yt-dlp and the archive for more than their ports
// say. Wrapping them must not take that away.
func TestSiteWrappersKeepEverything(t *testing.T) {
	var runner any = siteRunner{Runner: ytdlp.New(ytdlp.Options{})}
	for name, ok := range map[string]bool{
		"resolver":   implements[ports.Resolver](runner),
		"downloader": implements[ports.Downloader](runner),
		"recorder":   implements[ports.LiveRecorder](runner),
		"extras":     implements[ports.ExtrasFetcher](runner),
		"details":    implements[ports.DetailsFetcher](runner),
		"probed":     implements[ports.ProbedDownloader](runner),
		"sessions":   implements[sessionUser](runner),
		"kept video": implements[interface {
			KeptVideo(context.Context, domain.Info, domain.FetchOptions) (domain.Info, bool, error)
		}](runner),
	} {
		if !ok {
			t.Errorf("yt-dlp is not a %s any more", name)
		}
	}
	var archive any = twitchArchive{}
	for name, ok := range map[string]bool{
		"archive":          implements[ports.Archive](archive),
		"retry accounting": implements[ports.RetryAccountingArchive](archive),
		"key check":        implements[interface{ CheckKeys(context.Context) error }](archive),
		"search":           implements[ports.ArchiveSearch](archive),
		"own items": implements[interface {
			FindOwn(context.Context, domain.Info) (domain.ExistingItem, bool, error)
			Item(context.Context, string) (domain.ExistingItem, bool, error)
			UploadAnnounced(context.Context, domain.Item, bool, func(context.Context, domain.SentFile) error, func(context.Context) error, func(context.Context, int64) error) error
		}](archive),
	} {
		if !ok {
			t.Errorf("the archive has no %s any more", name)
		}
	}
}

func implements[T any](value any) bool {
	_, ok := value.(T)
	return ok
}

// loggingYtDlp installs a yt-dlp that writes its arguments into a file and fails
// with the given messages, one per call.
func loggingYtDlp(t *testing.T, messages ...string) (runner siteRunner, calls func() []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	var script strings.Builder
	fmt.Fprintf(&script, "#!/bin/sh\nn=$(cat %[1]q 2>/dev/null | wc -l)\necho \"$*\" >> %[1]q\ncase $n in\n", log)
	for i, message := range messages {
		fmt.Fprintf(&script, "%d) echo %q >&2 ;;\n", i, message)
	}
	script.WriteString("*) echo 'ERROR: unexpected call' >&2 ;;\nesac\nexit 1\n")
	binary := filepath.Join(dir, "yt-dlp")
	if err := os.WriteFile(binary, []byte(script.String()), 0o700); err != nil { //nolint:gosec // G306: a program
		t.Fatal(err)
	}
	return newSiteRunner(ytdlp.New(ytdlp.Options{Binary: binary, TempDir: dir}), config.Default(), nil), func() []string {
		data, err := os.ReadFile(log) //nolint:gosec // G304: file of this test
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
}

func withLogin(calls []string) []bool {
	used := make([]bool, len(calls))
	for i, call := range calls {
		used[i] = strings.Contains(call, "--cookies ")
	}
	return used
}

func TestDownloadsUseTheLoginOnlyWhenTwitchWantsIt(t *testing.T) {
	const (
		subscribers = "ERROR: [twitch:vod] 2966000003: You must be logged into an account that has access to this subscriber-only content"
		broken      = "ERROR: [twitch:vod] 2966000003: something else"
	)
	cookies := filepath.Join(t.TempDir(), "cookies.txt")
	if err := os.WriteFile(cookies, []byte("# Netscape HTTP Cookie File\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		url      string
		messages []string
		login    []bool
	}{
		"public":          {vodURL, []string{broken}, []bool{false}},
		"for subscribers": {vodURL, []string{subscribers, broken}, []bool{false, true}},
		"another site":    {"https://video.example/watch", []string{broken}, []bool{true}},
	} {
		runner, calls := loggingYtDlp(t, tc.messages...)
		if _, err := runner.Download(t.Context(), tc.url, t.TempDir(), domain.FetchOptions{CookiesFile: cookies}); err == nil {
			t.Errorf("%s: no error", name)
		}
		if got := withLogin(calls()); !slices.Equal(got, tc.login) {
			t.Errorf("%s: login used %v, want %v", name, got, tc.login)
		}
	}
}

// The links in the metadata of a closed video work without the login that has read it.
// With them, the download would look like that of a public video.
func TestTwitchVideosAreNotDownloadedFromOldMetadata(t *testing.T) {
	const refused = "ERROR: [twitch:vod] 2966000003: You must be logged into an account that has access to this subscriber-only content"
	for url, loads := range map[string]bool{vodURL: false, "https://video.example/watch": true} {
		runner, calls := loggingYtDlp(t, refused, refused, refused)
		info := domain.Info{ID: "v2966000003", Raw: []byte(`{"id":"v2966000003"}`)}
		if _, err := runner.DownloadProbed(t.Context(), url, info, t.TempDir(), domain.FetchOptions{}); !errors.Is(err, domain.ErrMembersOnly) {
			t.Errorf("%s: %v", url, err)
		}
		if got := strings.Contains(calls()[0], "--load-info-json"); got != loads {
			t.Errorf("%s: old metadata used: %v", url, got)
		}
	}
}

func TestDetailsOfAStreamAreFetchedWithoutTheTwitchLogin(t *testing.T) {
	cookies := filepath.Join(t.TempDir(), "cookies.txt")
	if err := os.WriteFile(cookies, []byte("# Netscape HTTP Cookie File\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for url, login := range map[string]bool{streamURL: false, vodURL: false, "https://video.example/watch": true} {
		runner, calls := loggingYtDlp(t, "ERROR: something else")
		if _, err := runner.Details(t.Context(), ports.DetailsRequest{URL: url, Dir: t.TempDir(), Fetch: domain.FetchOptions{CookiesFile: cookies}}); err == nil {
			t.Errorf("%s: no error", url)
		}
		if got := withLogin(calls()); !slices.Equal(got, []bool{login}) {
			t.Errorf("%s: login used %v, want %v", url, got, login)
		}
	}
}

func TestDownloadedVideoIsDescribedLikeAProbedOne(t *testing.T) {
	raw := `{"uploader_id":"example_streamer","timestamp":1798021359,"formats":[{"url":` +
		`"https://d.cloudfront.net/402d8c972894f35bd268_example_streamer_316000000001_1798021352/chunked/index-dvr.m3u8"}]}`
	info := domain.Info{ID: "v2966000003", Extractor: "twitch:vod", WebpageURL: vodURL + "?t=5", LiveStatus: "was_live", Duration: 3600, Raw: []byte(raw)}
	resolver := twitch.Resolver{Now: func() time.Time { return time.Unix(1798021352, 0).Add(3 * time.Hour) }}
	var logins []string
	download := func(opts domain.FetchOptions) (ports.Download, error) {
		if logins = append(logins, opts.CookiesFile); opts.CookiesFile == "" {
			return ports.Download{}, fmt.Errorf("yt-dlp: %w", domain.ErrMembersOnly)
		}
		return ports.Download{Info: info, Files: []domain.File{{Name: "v2966000003.mp4"}}}, nil
	}
	got, err := downloadTwitch(t.Context(), resolver, domain.FetchOptions{CookiesFile: "cookies.txt"}, download)
	if err != nil || got.Info.StreamID != "316000000001" || got.Info.Availability != "subscriber_only" || got.Info.WebpageURL != vodURL ||
		len(got.Files) != 1 || !slices.Equal(logins, []string{"", "cookies.txt"}) {
		t.Errorf("%+v, %v, logins %q", got, err, logins)
	}
	if got, err := downloadTwitch(t.Context(), resolver, domain.FetchOptions{}, download); !errors.Is(err, domain.ErrMembersOnly) || got.Info.ID != "" {
		t.Errorf("without a login: %+v, %v", got, err)
	}
}

func TestRecorderNeverGetsTheTwitchLogin(t *testing.T) {
	const cookies = "cookies.txt"
	for name, tc := range map[string]struct {
		request ports.LiveRecordRequest
		want    string
	}{
		"direct stream":          {ports.LiveRecordRequest{URL: streamURL}, ""},
		"past broadcast":         {ports.LiveRecordRequest{URL: vodURL}, ""},
		"known by its extractor": {ports.LiveRecordRequest{URL: "https://short.example/x", Info: domain.Info{Extractor: "twitch:stream"}}, ""},
		"another site":           {ports.LiveRecordRequest{URL: "https://www.youtube.com/watch?v=a", Info: domain.Info{Extractor: "youtube"}}, cookies},
	} {
		tc.request.Fetch.CookiesFile, tc.request.Fetch.Session = cookies, domain.SessionRef{ID: "s1", Owner: domain.OwnerOf(7)}
		if got := withoutTwitchLogin(tc.request).Fetch; got.CookiesFile != tc.want || got.Session.IsZero() != (tc.want == "") {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// And the recorder really gets the changed request: with the file, it would fail
	// at once, because the file does not exist.
	runner, calls := loggingYtDlp(t, "ERROR: [twitch:stream] 1: HTTP Error 403: Forbidden")
	_, err := runner.Record(t.Context(), ports.LiveRecordRequest{
		JobID: "job", ID: "316000000001", URL: streamURL, Dir: t.TempDir(), SegmentDuration: time.Minute, ResumeSequence: 1,
		Fetch: domain.FetchOptions{CookiesFile: filepath.Join(t.TempDir(), "missing.txt")},
	}, nil)
	if !errors.Is(err, domain.ErrBotCheck) || slices.Contains(withLogin(calls()), true) {
		t.Errorf("record: %v after %q", err, calls())
	}
}

// lentFiles counts who opens stored logins.
type lentFiles struct{ opened int }

func (f *lentFiles) Open(context.Context, domain.SessionRef) (string, func(), error) {
	f.opened++
	return "", nil, domain.ErrSessionNotFound
}

// Stored logins must reach yt-dlp behind the part that knows Twitch, and the fetcher of
// Twitch's chat.
func TestStoredLoginsReachTheTwitchParts(t *testing.T) {
	runner, _ := loggingYtDlp(t)
	fetcher := withTwitchChat(otherExtras{asked: new([]string)}, twitchchat.Options{Endpoint: "http://127.0.0.1:0"})
	archiver, files := &app.Archiver{Resolver: runner, Extras: &app.ExtrasPipeline{Fetcher: fetcher}}, &lentFiles{}
	(&accessParts{files: files}).attach(archiver)
	stored := domain.FetchOptions{Session: domain.SessionRef{ID: "s1", Owner: domain.OwnerOf(7)}}
	if _, err := runner.Runner.Probe(t.Context(), vodURL, stored); !errors.Is(err, domain.ErrSessionNotFound) || files.opened != 1 {
		t.Errorf("yt-dlp: %v after %d logins were opened", err, files.opened)
	}
	video := domain.Info{ID: "v2966000003", Extractor: "twitch:vod", LiveStatus: "was_live"}
	_, err := fetcher.ChatReplay(t.Context(), ports.ChatReplayRequest{Info: video, Dir: t.TempDir(), Fetch: stored, Closed: true})
	if !errors.Is(err, domain.ErrSessionNotFound) || files.opened != 2 {
		t.Errorf("chat: %v after %d logins were opened", err, files.opened)
	}
}

// itemServer is an archive that holds the given items.
func itemServer(t *testing.T, items map[string]string) (archive twitchArchive, asked *[]string) {
	t.Helper()
	asked = &[]string{}
	found := []map[string]string{}
	for id, document := range items {
		var known struct {
			Metadata struct {
				OriginalURL string `json:"originalurl"`
			} `json:"metadata"`
		}
		if json.Unmarshal([]byte(document), &known) == nil && known.Metadata.OriginalURL != "" {
			found = append(found, map[string]string{"identifier": id, "originalurl": known.Metadata.OriginalURL})
		}
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, isItem := strings.CutPrefix(r.URL.Path, "/metadata/")
		switch {
		case !isItem:
			*asked = append(*asked, "search")
			// The search of the archive finds words, so it shows every item of the channel.
			_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"numFound": len(found), "start": 0, "docs": found}})
		case items[id] == "error":
			*asked = append(*asked, id)
			w.WriteHeader(http.StatusForbidden)
		default:
			*asked = append(*asked, id)
			if items[id] == "" {
				fmt.Fprint(w, `{}`)
				return
			}
			fmt.Fprint(w, items[id])
		}
	}))
	t.Cleanup(server.Close)
	w := &wiring{info: buildinfo.Info{Version: "test"}, sys: System{ArchiveOptions: []iarchive.Option{
		iarchive.WithArchiveURL(server.URL), iarchive.WithHTTPClient(server.Client()),
	}}}
	client, err := w.archiveClient(iarchive.Credentials{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return twitchArchive{client}, asked
}

func item(url string, files ...string) string {
	list := make([]string, len(files))
	for i, name := range files {
		list[i] = fmt.Sprintf(`{"name":%q,"source":"original"}`, name)
	}
	return fmt.Sprintf(`{"metadata":{"originalurl":%q},"files":[%s]}`, url, strings.Join(list, ","))
}

func TestPastBroadcastOfARecordedStreamIsFound(t *testing.T) {
	const video, stream = "twitch-vod-v2966000003", "twitch-stream-316000000001"
	info := domain.Info{ID: "v2966000003", DisplayID: "v2966000003", Extractor: "twitch:vod", WebpageURL: vodURL, StreamID: "316000000001"}
	recorded := item(streamURL, "316000000001-000001.mkv", "316000000001.info.json")
	for name, tc := range map[string]struct {
		change func(*domain.Info)
		items  map[string]string
		want   string
		asked  []string
		fails  bool
	}{
		"nothing archived":        {items: nil, asked: []string{video, "search", stream}},
		"the stream was recorded": {items: map[string]string{stream: recorded}, want: stream, asked: []string{video, "search", stream}},
		"the video is archived": {
			items: map[string]string{video: item(vodURL, "v2966000003.mp4"), stream: recorded}, want: video, asked: []string{video},
		},
		"only a part of the stream": {
			items: map[string]string{stream: item(streamURL, "316000000001-000001.mkv", "316000000001-000002.mkv")}, asked: []string{video, "search", stream},
		},
		"only the item of a failed recording": {items: map[string]string{stream: item(streamURL, "316000000001.recording.json")}, asked: []string{video, "search", stream}},
		"stream unknown":                      {change: func(i *domain.Info) { i.StreamID = "" }, items: map[string]string{stream: recorded}, asked: []string{video, "search"}},
		"the stream itself": {change: func(i *domain.Info) {
			i.ID, i.DisplayID, i.Extractor, i.WebpageURL = "316000000002", "example_streamer", "twitch:stream", strings.Replace(streamURL, "0001", "0002", 1)
			i.StreamID = i.ID
		}, items: map[string]string{stream: recorded}, asked: []string{"twitch-stream-316000000002", "search"}},
		"no answer about the stream": {items: map[string]string{stream: "error"}, asked: []string{video, "search", stream}, fails: true},
	} {
		wanted := info
		if tc.change != nil {
			tc.change(&wanted)
		}
		archive, asked := itemServer(t, tc.items)
		got, found, err := archive.Find(t.Context(), wanted)
		if (err != nil) != tc.fails || found != (tc.want != "") || got.Identifier != tc.want {
			t.Errorf("%s: %+v %v %v", name, got, found, err)
		}
		if !slices.Equal(slices.Compact(slices.Clone(*asked)), tc.asked) {
			t.Errorf("%s: asked %q, want %q", name, *asked, tc.asked)
		}
	}
}

// yt-dlp gives every stream the address of its channel. With it, the second stream
// of a channel would count as archived.
func TestEachStreamOfAChannelIsAnItemOfItsOwn(t *testing.T) {
	archive, _ := itemServer(t, map[string]string{
		"twitch-stream-316000000001":     item(streamURL, "316000000001-000001.mkv"),
		"twitch-stream-example_streamer": item("https://www.twitch.tv/example_streamer", "old.mp4"), // made by another program
	})
	for id, want := range map[string]string{"316000000001": "twitch-stream-316000000001", "316000000002": ""} {
		stream := domain.Info{
			ID: id, DisplayID: "example_streamer", Extractor: "twitch:stream", StreamID: id,
			WebpageURL: "https://www.twitch.tv/example_streamer?stream=" + id,
		}
		got, found, err := archive.Find(t.Context(), stream)
		if err != nil || found != (want != "") || got.Identifier != want {
			t.Errorf("stream %s: %+v %v %v, want %q", id, got, found, err, want)
		}
	}
}

func openTestJobs(t *testing.T) *sqlstore.Store {
	t.Helper()
	store, err := sqlstore.Open(t.Context(), filepath.Join(t.TempDir(), "jobs.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestHandOverCreatesOneVideoJob(t *testing.T) {
	store := openTestJobs(t)
	began := time.Date(2026, 12, 23, 10, 22, 32, 0, time.UTC)
	recording := domain.Job{ID: "live", URL: streamURL, Kind: domain.JobLive, UserID: 7, ChatID: 9, Options: domain.JobOptions{
		Collection: "mine", Chat: domain.ChatMessages, Meta: domain.Metadata{"subject": {"x"}},
	}}
	take := handOver(store, recording)
	for range 2 { // the program may stop between the two steps
		if accepted, err := take(t.Context(), vodURL, began); err != nil || !accepted {
			t.Fatalf("%v %v", accepted, err)
		}
	}
	jobs, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{Limit: 10})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs %+v %v", jobs, err)
	}
	job := jobs[0]
	if job.URL != vodURL || job.Kind != domain.JobVideo || job.UserID != 7 || job.ChatID != 9 || !job.NotBefore.Equal(began) ||
		job.Options.Collection != "mine" || job.Options.Chat != domain.ChatMessages || domain.Metadata(job.Options.Meta).Get("subject") != "x" {
		t.Errorf("job %+v", job)
	}
}

// Nobody would archive the stream if the recording gave way to these.
func TestHandOverNeedsAJobThatRuns(t *testing.T) {
	store := openTestJobs(t)
	take := handOver(store, domain.Job{ID: "live", URL: streamURL, Kind: domain.JobLive})
	if _, err := take(t.Context(), vodURL, time.Time{}); err != nil {
		t.Fatal(err)
	}
	leased, ok, err := store.Lease(t.Context(), "worker", time.Minute)
	if err != nil || !ok {
		t.Fatalf("lease: %v %v", ok, err)
	}
	leased.State = domain.JobBlocked
	if err := store.Complete(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
	if accepted, err := take(t.Context(), vodURL, time.Time{}); err != nil || accepted {
		t.Errorf("a blocked job took over: %v %v", accepted, err)
	}
	_ = store.Close()
	if accepted, err := take(t.Context(), vodURL, time.Time{}); err == nil || accepted {
		t.Errorf("a closed queue took over: %v %v", accepted, err)
	}
	if handOver(nil, domain.Job{}) != nil {
		t.Error("without a queue there is nobody to hand over to")
	}
}

// The parts are connected in the program that really runs.
func TestProgramKnowsTwitch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	sys, _ := testSystem(t)
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	for _, live := range []string{config.TwitchPastBroadcast, config.TwitchRecord} {
		cfg := config.Default()
		cfg.Twitch.Live, cfg.ExtrasTimeout = live, config.Duration(7*time.Minute)
		record := live == config.TwitchRecord
		lookup, err := w.newLookup(t.Context(), cfg, paths, nil)
		requireSites(t, record, lookup, err)
		store := openTestJobs(t)
		shared := &sharedArchiver{w: w, cfg: cfg, paths: paths, segments: store, jobs: store}
		runner, err := shared.runner(t.Context(), domain.Job{Kind: domain.JobLive}, func(app.Event) {})
		recording, ok := runner.(*app.LiveArchiver)
		if !ok || recording.HandOver == nil || recording.Extras == nil || recording.ExtrasTimeout != 7*time.Minute {
			t.Fatalf("runner %#v, %v", runner, err)
		}
		requireSites(t, record, recording.Resolver, nil)
		requireSites(t, record, recording.Recorder, nil)
		archiver, err := shared.get(t.Context())
		requireSites(t, record, archiver.Resolver, err)
		requireSites(t, record, archiver.Downloader, nil)
		if !implements[twitchArchive](archiver.Store) {
			t.Errorf("archive %T", archiver.Store)
		}
	}
}

func requireSites(t *testing.T, record bool, part any, err error) {
	t.Helper()
	if site, ok := part.(siteRunner); err != nil || !ok || site.twitch.RecordRunning != record {
		t.Fatalf("%T, %v; want one that knows Twitch and records: %v", part, err, record)
	}
}
