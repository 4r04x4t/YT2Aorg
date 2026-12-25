package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/metadata"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	oneChatEvent = `{"replayChatItemAction":{"actions":[{"addChatItemAction":{"item":{"liveChatTextMessageRenderer":{` +
		`"message":{"runs":[{"text":"<b>hi</b> 😀"}]},"authorName":{"simpleText":"@viewer"},"authorExternalChannelId":"UCviewer",` +
		`"authorPhoto":{"thumbnails":[{"url":"https://yt3.ggpht.com/a"}]}}}}}],"videoOffsetTimeMsec":"1000"}}` + "\n"
	threeComments = `{"comments":[{"id":"a","parent":"root","author":"@one","text":"from 203.0.113.9 <script>"},` +
		`{"id":"a.b","parent":"a","author":"@two","text":"\u05e9\u05dc\u05d5\u05dd"},{"id":"c","parent":"root","text":"x"}],"comment_count":3}`
	hasChat   = `"subtitles":{"live_chat":[{"url":"https://www.youtube.com/watch?v=x"}]}`
	twoOfMany = `{"comments":[{"id":"a","parent":"root","text":"x"},{"id":"b","parent":"root","text":"y"}],"comment_count":2}`
)

// extrasFetch is what the fake fetcher does for one kind of extra.
type extrasFetch struct {
	content string
	err     error
	// during, when set, runs while the extra is fetched.
	during func(ctx context.Context, dir string) error
}

// extrasEnv archives videos with extras and records the order of all steps.
type extrasEnv struct {
	*env
	t              *testing.T
	comments, chat extrasFetch
	avatarErr      error
	// uploading, when set, runs before every upload.
	uploading func()
	// avatar, when set, answers the requests for pictures, and avatarDuring runs
	// during each of them.
	avatar         func(request int) ([]byte, error)
	avatarDuring   func(context.Context)
	avatarRequests int

	mu    sync.Mutex
	steps []string
	// commentRequests and chatRequests are what the fetcher was asked for.
	commentRequests []ports.CommentsRequest
	chatRequests    []ports.ChatReplayRequest
	// files holds the contents of every uploaded file.
	files map[string]string
	items []domain.Item
}

func newExtrasEnv(t *testing.T) *extrasEnv {
	t.Helper()
	e := &extrasEnv{env: newEnv(), t: t, files: map[string]string{},
		comments: extrasFetch{content: threeComments}, chat: extrasFetch{content: oneChatEvent}}
	for url, id := range map[string]string{videoURL: "aaaaaaaaaaa", video2URL: "bbbbbbbbbbb"} {
		e.setInfo(url, id, `"comment_count":3,`+hasChat)
	}
	return e
}

func (e *extrasEnv) setInfo(url, id, fields string) {
	info := testInfo(id, url)
	info.Duration = 11400
	info.Raw = []byte(`{"id":"` + id + `","ip":"203.0.113.7",` + fields + `}`)
	e.resolver.infos[url], e.downloader.infos[url] = info, info
}

// makePublic lets queued jobs publish the videos.
func (e *extrasEnv) makePublic() {
	for url, info := range e.downloader.infos {
		info.Availability = "public"
		e.resolver.infos[url], e.downloader.infos[url] = info, info
	}
}

func (e *extrasEnv) step(format string, args ...any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.steps = append(e.steps, fmt.Sprintf(format, args...))
}

func (e *extrasEnv) archiver() *Archiver {
	a := e.env.archiver(e.t)
	a.Items = scrubbingItems{}
	a.Store = &extrasArchive{fakeArchive: e.archive, env: e}
	a.Downloader = extrasDownloader{e}
	a.Extras = &ExtrasPipeline{Fetcher: extrasFetcher{e}, Timeout: time.Minute,
		Chat: &livechat.Processor{AvatarFetcher: fakeAvatars{e}},
		Now:  func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) }}
	return a
}

func extrasOptions() Options {
	return Options{Collection: "opensource_movies", Chat: domain.ChatMessagesAndAvatars,
		Comments: domain.CommentOptions{Mode: domain.CommentsAll}}
}

// run archives one video, which must succeed whatever happens to its extras.
func (e *extrasEnv) run(a *Archiver, opts Options) Result {
	e.t.Helper()
	rep, err := a.Archive(e.t.Context(), videoURL, opts)
	if err != nil || len(rep.Results) != 1 {
		e.t.Fatalf("Archive = %+v, %v", rep, err)
	}
	res := rep.Results[0]
	if res.Status != StatusDone || res.Err != nil {
		e.t.Fatalf("the video was not archived: %s, %v", res.Status, res.Err)
	}
	if e.files["aaaaaaaaaaa.webm"] != "media" {
		e.t.Fatalf("the video is missing from %q", e.names())
	}
	if c := &a.claims; c.total != 0 || c.data != 0 || c.disk[a.WorkDir] != 0 {
		e.t.Errorf("room was not given back: %d bytes, %d data", c.total, c.data)
	}
	if left, _ := os.ReadDir(a.WorkDir); len(left) != 0 {
		e.t.Errorf("files stay in the work directory: %v", left)
	}
	return res
}

// commentGaps returns the warnings that say that not all comments are there.
func (e *extrasEnv) commentGaps(res Result) []error {
	return slices.DeleteFunc(slices.Clone(res.Warnings), func(err error) bool {
		var warning *ExtraWarning
		return !errors.As(err, &warning) || warning.Extra != ExtraComments || warning.Gap != GapPart
	})
}

func (e *extrasEnv) names() []string {
	var names []string
	for _, item := range e.items {
		for _, file := range item.Files {
			names = append(names, file.Name)
		}
	}
	slices.Sort(names)
	return names
}

func (e *extrasEnv) info() (doc struct {
	Comments []map[string]any `json:"comments"`
	Count    *int             `json:"comment_count"`
	IP       string           `json:"ip"`
}) {
	e.t.Helper()
	if err := json.Unmarshal([]byte(e.files["aaaaaaaaaaa.info.json"]), &doc); err != nil {
		e.t.Fatalf("info.json is broken: %v", err)
	}
	return doc
}

type scrubbingItems struct{ fakeItems }

func (scrubbingItems) Scrub(raw []byte) ([]byte, error) { return metadata.Scrub(raw) }

type extrasDownloader struct{ env *extrasEnv }

func (d extrasDownloader) Download(ctx context.Context, url, dir string, opts domain.FetchOptions) (ports.Download, error) {
	if left, _ := os.ReadDir(filepath.Dir(dir)); len(left) != 1 {
		d.env.t.Errorf("another video is still on disk: %v", left)
	}
	d.env.step("download %s", d.env.downloader.infos[url].ID)
	return d.env.downloader.Download(ctx, url, dir, opts)
}

type extrasArchive struct {
	*fakeArchive
	env *extrasEnv
}

func (a *extrasArchive) Upload(ctx context.Context, item domain.Item) error {
	a.env.step("upload %s", item.Identifier)
	if a.env.uploading != nil {
		a.env.uploading()
	}
	for _, file := range item.Files {
		data, err := os.ReadFile(file.Path)
		if err != nil || int64(len(data)) != file.Size {
			a.env.t.Errorf("%s: %d bytes announced, %d there, %v", file.Name, file.Size, len(data), err)
		}
		a.env.files[file.Name] = string(data)
	}
	a.env.items = append(a.env.items, item)
	return a.fakeArchive.Upload(ctx, item)
}

func (a *extrasArchive) UploadWithRetryCharge(ctx context.Context, item domain.Item, _ func(context.Context, int64) error) error {
	return a.Upload(ctx, item)
}

func (a *extrasArchive) Verify(ctx context.Context, item domain.Item) error {
	a.env.step("verify %s", item.Identifier)
	return a.fakeArchive.Verify(ctx, item)
}

type extrasFetcher struct{ env *extrasEnv }

func (f extrasFetcher) write(ctx context.Context, dir string, fetch extrasFetch) (string, error) {
	if fetch.during != nil {
		if err := fetch.during(ctx, dir); err != nil {
			return "", err
		}
	}
	if fetch.content == "" {
		return "", fetch.err
	}
	path := filepath.Join(dir, "raw")
	if fetch.content == "empty" {
		return path, fetch.err
	}
	if err := os.WriteFile(path, []byte(fetch.content), 0o600); err != nil {
		return "", err
	}
	return path, fetch.err
}

func (f extrasFetcher) Comments(ctx context.Context, request ports.CommentsRequest) (string, error) {
	f.env.step("comments")
	f.env.commentRequests = append(f.env.commentRequests, request)
	return f.write(ctx, request.Dir, f.env.comments)
}

func (f extrasFetcher) ChatReplay(ctx context.Context, request ports.ChatReplayRequest) (string, error) {
	f.env.step("chat")
	f.env.chatRequests = append(f.env.chatRequests, request)
	return f.write(ctx, request.Dir, f.env.chat)
}

// lostFiles names files that do not exist.
type lostFiles struct{}

func (lostFiles) Comments(_ context.Context, request ports.CommentsRequest) (string, error) {
	return filepath.Join(request.Dir, "lost"), nil
}

func (lostFiles) ChatReplay(_ context.Context, request ports.ChatReplayRequest) (string, error) {
	return filepath.Join(request.Dir, "lost"), nil
}

type withoutInfo struct{ env *extrasEnv }

func (d withoutInfo) Download(ctx context.Context, url, dir string, opts domain.FetchOptions) (ports.Download, error) {
	dl, err := d.env.downloader.Download(ctx, url, dir, opts)
	dl.Files = dl.Files[:1]
	return dl, err
}

type fakeAvatars struct{ env *extrasEnv }

func (f fakeAvatars) Fetch(ctx context.Context, _ string) ([]byte, string, error) {
	f.env.avatarRequests++
	if f.env.avatarDuring != nil {
		f.env.avatarDuring(ctx)
	}
	if f.env.avatar != nil {
		data, err := f.env.avatar(f.env.avatarRequests)
		return data, "image/png", err
	}
	return []byte("picture"), "image/png", f.env.avatarErr
}

func TestExtrasBecomePartOfTheItem(t *testing.T) {
	e := newExtrasEnv(t)
	res := e.run(e.archiver(), extrasOptions())
	if len(res.Warnings) != 0 {
		t.Fatalf("warnings = %v", res.Warnings)
	}
	want := []string{"aaaaaaaaaaa.chat_avatars.zip", "aaaaaaaaaaa.comments.html", "aaaaaaaaaaa.info.json",
		"aaaaaaaaaaa.live_chat.html", "aaaaaaaaaaa.live_chat.json", "aaaaaaaaaaa.webm"}
	if got := e.names(); !slices.Equal(got, want) {
		t.Fatalf("files = %q", got)
	}
	if got := strings.Join(e.steps, ", "); got !=
		"download aaaaaaaaaaa, comments, chat, upload youtube-aaaaaaaaaaa, verify youtube-aaaaaaaaaaa" {
		t.Errorf("steps = %s", got)
	}
	if e.files["aaaaaaaaaaa.live_chat.json"] != oneChatEvent {
		t.Error("the chat replay was changed")
	}
	if res.Extras.Comments == nil || *res.Extras.Comments != (domain.CommentsReport{Count: 3, Total: 3, Cut: domain.CutNone}) {
		t.Errorf("comments report = %+v", res.Extras.Comments)
	}
	if res.Extras.Chat == nil || *res.Extras.Chat != (domain.ChatReport{
		Lines: 1, Last: time.Second, Length: 11400 * time.Second, Page: true, Avatars: true}) {
		t.Errorf("chat report = %+v", res.Extras.Chat)
	}
	if _, ok := e.items[0].Metadata["notes"]; ok {
		t.Error("a complete item needs no note")
	}
}

func TestExtrasKeepWhatPeopleWrote(t *testing.T) {
	e := newExtrasEnv(t)
	e.run(e.archiver(), extrasOptions())
	doc := e.info()
	if len(doc.Comments) != 3 || doc.Count == nil || *doc.Count != 3 || doc.IP != "0.0.0.0" {
		t.Errorf("info.json = %+v", doc)
	}
	if doc.Comments[0]["text"] != "from 203.0.113.9 <script>" || doc.Comments[1]["text"] != "שלום" {
		t.Errorf("comments were changed: %v", doc.Comments)
	}
	page := e.files["aaaaaaaaaaa.comments.html"]
	if !strings.Contains(page, "Title aaaaaaaaaaa") || !strings.Contains(page, "3 comments.") || strings.Contains(page, "<script") {
		t.Errorf("page = %s", page)
	}
}

// Pages count a few comments that nobody can see. Nothing is missing then.
func TestExtrasTolerateHiddenComments(t *testing.T) {
	for announced, cut := range map[int]domain.CommentCut{107: domain.CutNone, 113: domain.CutNone, 120: domain.CutFewer} {
		e := newExtrasEnv(t)
		e.setInfo(videoURL, "aaaaaaaaaaa", fmt.Sprintf(`"comment_count":%d`, announced))
		e.comments.content = manyComments(107)
		res := e.run(e.archiver(), extrasOptions())
		if c := res.Extras.Comments; c == nil || c.Cut != cut || (e.items[0].Metadata["notes"] != nil) != (cut != domain.CutNone) {
			t.Errorf("%d announced: %+v, notes %q", announced, c, e.items[0].Metadata["notes"])
		}
		if want := map[bool]int{true: 107, false: announced}[cut == domain.CutNone]; *e.info().Count != want {
			t.Errorf("%d announced: comment_count = %d, want %d", announced, *e.info().Count, want)
		}
	}
}

func TestExtrasRequests(t *testing.T) {
	e := newExtrasEnv(t)
	opts := extrasOptions()
	opts.Fetch.Proxy = "socks5://127.0.0.1:1"
	e.run(e.archiver(), opts)
	if request := e.commentRequests[0]; request.URL != videoURL || request.Fetch.Proxy != opts.Fetch.Proxy ||
		request.Timeout != time.Minute || request.Comments.Limit != domain.DefaultAllComments {
		t.Errorf("comments request = %+v", request)
	}
	if request := e.chatRequests[0]; request.VideoDir == "" || filepath.Dir(filepath.Dir(request.Dir)) != request.VideoDir {
		t.Errorf("the metadata is written to %q, the chat to %q", request.VideoDir, request.Dir)
	}
	if request := e.chatRequests[0]; !strings.Contains(string(request.Info.Raw), "203.0.113.7") || request.Fetch.Proxy != opts.Fetch.Proxy {
		t.Errorf("chat request = %+v", request)
	}
	if !slices.ContainsFunc(e.events, func(ev Event) bool { return ev.Kind == EventExtras }) {
		t.Error("no event tells that extras are fetched")
	}
}

func TestExtrasAreOffByDefault(t *testing.T) {
	e := newExtrasEnv(t)
	res := e.run(e.archiver(), Options{})
	if !res.Plan.Empty() || len(e.commentRequests)+len(e.chatRequests) != 0 || len(e.names()) != 2 {
		t.Fatalf("result = %+v, files %q", res, e.names())
	}
	if strings.Contains(e.files["aaaaaaaaaaa.info.json"], `"comments"`) {
		t.Error("info.json has comments")
	}
}

// Only an item that is created now gets extras. One that exists stays as it is.
func TestExtrasDoNotTouchExistingItems(t *testing.T) {
	e := newExtrasEnv(t)
	e.archive.existing["youtube-aaaaaaaaaaa"] = domain.ExistingItem{Identifier: "youtube-aaaaaaaaaaa", HasMedia: true}
	rep, err := e.archiver().Archive(t.Context(), videoURL, extrasOptions())
	if err != nil || rep.Results[0].Status != StatusSkipped || len(e.steps) != 0 {
		t.Fatalf("%+v, %v, steps %q", rep, err, e.steps)
	}
}

func TestExtrasPlanOfADryRun(t *testing.T) {
	e := newExtrasEnv(t)
	opts := extrasOptions()
	opts.DryRun = true
	rep, err := e.archiver().Archive(t.Context(), videoURL, opts)
	if err != nil || rep.Results[0].Status != StatusPlanned || len(e.steps) != 0 {
		t.Fatalf("%+v, %v, steps %q", rep, err, e.steps)
	}
	plan := rep.Results[0].Plan
	if !plan.Comments.Enabled() || plan.CommentCount != 3 || plan.Chat != domain.ChatMessagesAndAvatars {
		t.Errorf("plan = %+v", plan)
	}
}

func TestPlanExtras(t *testing.T) {
	all := domain.CommentOptions{Mode: domain.CommentsAll, Limit: 9}
	tests := map[string]struct {
		raw            string
		comments, chat bool
		count          int
	}{
		"nothing known":     {`{}`, true, false, 0},
		"no comments":       {`{"comment_count":0}`, false, false, 0},
		"both":              {`{"comment_count":7.0,"subtitles":{"live_chat":[{}],"en":[{}]}}`, true, true, 7},
		"other subtitles":   {`{"comment_count":null,"subtitles":{"en":[{}]}}`, true, false, 0},
		"empty replay":      {`{"subtitles":{"live_chat":[]}}`, true, false, 0},
		"unexpected types":  {`{"comment_count":"many","subtitles":[1]}`, true, false, 0},
		"impossible number": {`{"comment_count":1e300}`, true, false, 1e15},
		"negative":          {`{"comment_count":-5}`, false, false, 0},
		"not JSON":          {`<html>`, true, false, 0},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			plan := PlanExtras(domain.Info{Raw: []byte(test.raw)}, all, domain.ChatMessages)
			if plan.Comments.Enabled() != test.comments || plan.Chat.Enabled() != test.chat || plan.CommentCount != test.count {
				t.Fatalf("plan = %+v", plan)
			}
			if off := PlanExtras(domain.Info{Raw: []byte(test.raw)}, domain.CommentOptions{Mode: domain.CommentsOff}, domain.ChatOff); !off.Empty() {
				t.Fatalf("plan without extras = %+v", off)
			}
		})
	}
}

// A recording gets the chat and no comments, whatever its page announces.
func TestPlanExtrasOfStreams(t *testing.T) {
	all := domain.CommentOptions{Mode: domain.CommentsAll}
	for _, test := range []struct {
		status, raw string
		chat        domain.ChatMode
	}{
		{"is_live", `{"comment_count":7,` + hasChat + `}`, domain.ChatMessages},
		{"is_live", `{"comment_count":7}`, domain.ChatOff},
		{"is_upcoming", `{}`, domain.ChatMessages},
	} {
		plan := PlanExtras(domain.Info{LiveStatus: test.status, Raw: []byte(test.raw)}, all, domain.ChatMessages)
		if plan != (ExtrasPlan{Chat: test.chat, Recording: true}) {
			t.Errorf("%s: %+v", test.status, plan)
		}
	}
	if plan := PlanExtras(domain.Info{LiveStatus: "was_live", Raw: []byte(`{` + hasChat + `}`)}, all, domain.ChatMessages); plan.Recording || !plan.Comments.Enabled() {
		t.Errorf("finished stream: %+v", plan)
	}
}

// brokenDisk cannot tell the free space after the first time.
// brokenDisk answers until the video has its room: once before its page is read and
// once for its claim.
type brokenDisk struct{ asked *int }

func (d brokenDisk) Free(string) (uint64, error) {
	if *d.asked++; *d.asked > 2 {
		return 0, errors.New("statfs: input/output error")
	}
	return 1 << 30, nil
}

// Whatever happens to the extras, the video is archived and the warning says
// what is missing.
func TestExtrasFailuresKeepTheVideo(t *testing.T) {
	const commentsPage, chatFile, chatPage = "aaaaaaaaaaa.comments.html", "aaaaaaaaaaa.live_chat.json", "aaaaaaaaaaa.live_chat.html"
	broken := errors.New("connection reset")
	botCheck := fmt.Errorf("yt-dlp: %w: HTTP Error 429", domain.ErrBotCheck)
	tests := map[string]struct {
		change  func(e *extrasEnv, a *Archiver)
		missing []string // files that must not be there; the others must
		want    []string // starts of the warnings
	}{
		"comments fail": {func(e *extrasEnv, _ *Archiver) { e.comments = extrasFetch{err: broken} },
			[]string{commentsPage}, []string{"comments not archived: connection reset"}},
		"comments are cut off by an error": {func(e *extrasEnv, _ *Archiver) {
			e.comments = extrasFetch{content: `{"comments":[{"id":"a","text":"x"}]}`, err: broken}
		}, nil, []string{"comments not complete: connection reset"}},
		"bot check while fetching comments": {func(e *extrasEnv, _ *Archiver) { e.comments = extrasFetch{err: botCheck} },
			[]string{commentsPage, chatFile, chatPage},
			[]string{"comments not archived: yt-dlp: blocked by bot check", "chat replay not archived: not requested: blocked by bot check"}},
		"comments are not JSON": {func(e *extrasEnv, _ *Archiver) { e.comments.content = "<html>" },
			[]string{commentsPage}, []string{"comments not archived: invalid video metadata"}},
		"comments are cut off in the middle": {func(e *extrasEnv, _ *Archiver) { e.comments.content = threeComments[:150] },
			nil, []string{"comments not complete: invalid video metadata"}},
		"comments end early although their number is known": {func(e *extrasEnv, _ *Archiver) {
			e.comments.content = `{"comment_count":2,"comments":[{"id":"a"},`
		}, nil, []string{"comments not complete: invalid video metadata"}},
		"comments vanish": {func(e *extrasEnv, _ *Archiver) { e.comments = extrasFetch{} },
			[]string{commentsPage}, []string{"comments not archived: nothing was fetched"}},
		"comments are turned off": {func(e *extrasEnv, _ *Archiver) {
			e.setInfo(videoURL, "aaaaaaaaaaa", hasChat)
			e.comments.content = `{"comments":null}`
		}, []string{commentsPage}, nil},
		"nobody commented": {func(e *extrasEnv, _ *Archiver) {
			e.setInfo(videoURL, "aaaaaaaaaaa", hasChat)
			e.comments.content = `{"comments":[],"comment_count":0}`
		}, []string{commentsPage}, nil},
		"none of the announced comments came": {func(e *extrasEnv, _ *Archiver) { e.comments.content = `{"comments":[],"comment_count":0}` },
			[]string{commentsPage}, []string{"comments not archived: the page announces comments, but the site sent none"}},
		"announced comments are turned off": {func(e *extrasEnv, _ *Archiver) { e.comments.content = `{"comments":null}` },
			[]string{commentsPage}, []string{"comments not archived: the page announces comments, but the site sent none"}},
		"yt-dlp lost some although it tells a number": {func(e *extrasEnv, _ *Archiver) { e.comments.err = domain.ErrIncompleteDownload },
			nil, []string{"comments not complete: download incomplete"}},
		"the link leads to another video": {func(e *extrasEnv, _ *Archiver) {
			e.comments.content = `{"id":"bbbbbbbbbbb","extractor":"youtube",` + threeComments[1:]
		}, []string{commentsPage}, []string{"comments not archived: the link leads to another video by now (youtube bbbbbbbbbbb)"}},
		"the link leads to another site": {func(e *extrasEnv, _ *Archiver) {
			e.comments.content = `{"id":"aaaaaaaaaaa","extractor":"vimeo",` + threeComments[1:]
		}, []string{commentsPage}, []string{"comments not archived: the link leads to another video by now (vimeo aaaaaaaaaaa)"}},
		"comments of this video": {func(e *extrasEnv, _ *Archiver) {
			e.comments.content = `{"id":"aaaaaaaaaaa","extractor":"youtube",` + threeComments[1:]
		}, nil, nil},
		"time is over just at the end": {func(e *extrasEnv, _ *Archiver) { e.comments.err = context.DeadlineExceeded }, nil, nil},
		"time is over": {func(e *extrasEnv, _ *Archiver) {
			e.comments = extrasFetch{content: `{"comments":[{"id":"a"}]}`, err: context.DeadlineExceeded}
		}, nil, []string{"comments not complete: context deadline exceeded"}},
		"chat fails": {func(e *extrasEnv, _ *Archiver) { e.chat = extrasFetch{err: broken} },
			[]string{chatFile, chatPage}, []string{"chat replay not archived: connection reset"}},
		"chat is cut off": {func(e *extrasEnv, _ *Archiver) { e.chat.err = domain.ErrIncompleteDownload },
			nil, []string{"chat replay not complete: download incomplete"}},
		"nobody chatted": {func(e *extrasEnv, _ *Archiver) {
			e.chat.during = func(_ context.Context, dir string) error { return os.WriteFile(filepath.Join(dir, "raw"), nil, 0o600) }
			e.chat.content = ""
		}, []string{chatFile, chatPage}, []string{"chat replay not archived: nothing was fetched"}},
		"an empty chat replay": {func(e *extrasEnv, _ *Archiver) {
			e.chat.during = func(_ context.Context, dir string) error { return os.WriteFile(filepath.Join(dir, "raw"), nil, 0o600) }
			e.chat.content = "empty"
		}, []string{chatFile, chatPage}, nil},
		"chat cannot be rendered": {func(e *extrasEnv, _ *Archiver) { e.chat.content = "nonsense\n" },
			[]string{chatPage}, []string{"chat replay without a readable page: parse live chat line"}},
		"the end of the chat is damaged": {func(e *extrasEnv, _ *Archiver) { e.chat.content = oneChatEvent + "nonsense\n" },
			nil, []string{"chat replay not complete: live chat ends with an incomplete line"}},
		"a picture is gone": {func(e *extrasEnv, _ *Archiver) { e.avatarErr = broken },
			nil, []string{"chat replay without 1 profile pictures: fetch avatar for UCviewer: connection reset"}},
		"free space unknown": {func(_ *extrasEnv, a *Archiver) { a.Disk = brokenDisk{new(int)} },
			[]string{commentsPage, chatFile, chatPage}, []string{"comments not archived: check free space", "chat replay not archived: check free space"}},
		"not supported": {func(_ *extrasEnv, a *Archiver) { a.Extras = nil },
			[]string{commentsPage, chatFile, chatPage}, []string{"comments not archived: this is not supported", "chat replay not archived: this is not supported"}},
		"a file that is not there": {func(_ *extrasEnv, a *Archiver) { a.Extras.Fetcher = lostFiles{} },
			[]string{commentsPage, chatFile, chatPage}, []string{"comments not archived: fetched file", "chat replay not archived: fetched file"}},
		"no info.json": {func(e *extrasEnv, a *Archiver) { a.Downloader = withoutInfo{e} },
			[]string{commentsPage, chatFile, chatPage, "aaaaaaaaaaa.info.json"},
			[]string{"comments not archived: the download has no info.json", "chat replay not archived: the download has no info.json"}},
		"no renderer": {func(_ *extrasEnv, a *Archiver) { a.Extras.Chat = nil }, []string{chatPage}, nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			e := newExtrasEnv(t)
			a := e.archiver()
			test.change(e, a)
			res := e.run(a, extrasOptions())
			for _, name := range []string{commentsPage, chatFile, chatPage, "aaaaaaaaaaa.info.json"} {
				if _, there := e.files[name]; there == slices.Contains(test.missing, name) {
					t.Errorf("%s: there = %t", name, there)
				}
			}
			if len(res.Warnings) != len(test.want) {
				t.Fatalf("warnings = %v, want %q", res.Warnings, test.want)
			}
			for i, warning := range res.Warnings {
				if !strings.HasPrefix(warning.Error(), test.want[i]) {
					t.Errorf("warning = %q, want %q", warning, test.want[i])
				}
			}
			if _, there := e.files["aaaaaaaaaaa.info.json"]; !there {
				return
			}
			if _, there := e.files[commentsPage]; there != (len(e.info().Comments) > 0) {
				t.Error("the info.json and the page disagree")
			}
			if c := res.Extras.Comments; c != nil && c.Count > 0 && (c.Cut == domain.CutNone) != (len(e.commentGaps(res)) == 0) {
				t.Errorf("comments report = %+v with warnings %q", c, test.want)
			}
		})
	}
}

func TestExtrasSayWhatTheLimitsCut(t *testing.T) {
	tests := map[string]struct {
		comments domain.CommentOptions
		content  string
		cut      domain.CommentCut
		count    int
		note     string
	}{
		"count": {domain.CommentOptions{Mode: domain.CommentsAll, Limit: 2}, twoOfMany, domain.CutLimit, 2,
			"Comments of the original page: 2 of about 4000 comments; the archive was set to keep no more than that."},
		"selection": {domain.CommentOptions{Mode: domain.CommentsTop}, thread(domain.TopReplies), domain.CutSelection, 11,
			"Comments of the original page: 11 of about 4000 comments; a selection by relevance, with a few replies each."},
		"lost without an error": {domain.CommentOptions{Mode: domain.CommentsAll}, twoOfMany, domain.CutFewer, 2,
			"Comments of the original page: 2 of about 4000 comments; the page sent no more than that."},
		"no selection explains it": {domain.CommentOptions{Mode: domain.CommentsTop}, thread(domain.TopReplies - 1), domain.CutFewer, 10,
			"Comments of the original page: 10 of about 4000 comments; the page sent no more than that."},
		"bytes": {domain.CommentOptions{Mode: domain.CommentsAll, MaxBytes: 100_000}, manyComments(3_000), domain.CutSize, 0,
			"the archive was set to keep no larger list."},
		"another site ignores the limit": {domain.CommentOptions{Mode: domain.CommentsAll, Limit: 10}, manyComments(50), domain.CutLimit, 10,
			"10 of about 4000 comments"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			e := newExtrasEnv(t)
			e.setInfo(videoURL, "aaaaaaaaaaa", `"comment_count":4000,`+hasChat)
			e.comments.content = test.content
			opts := extrasOptions()
			opts.Comments = test.comments
			opts.Meta = map[string][]string{"notes": {"mine"}}
			res := e.run(e.archiver(), opts)
			report := res.Extras.Comments
			if report == nil || report.Cut != test.cut || test.count != 0 && report.Count != test.count || len(res.Warnings) != 0 {
				t.Fatalf("report = %+v, warnings %v", report, res.Warnings)
			}
			doc := e.info()
			if len(doc.Comments) != report.Count || *doc.Count != 4000 {
				t.Errorf("info.json has %d comments of %d", len(doc.Comments), *doc.Count)
			}
			notes := e.items[0].Metadata["notes"]
			if len(notes) != 2 || notes[0] != "mine" || !strings.Contains(notes[1], test.note) {
				t.Errorf("notes = %q", notes)
			}
			if !strings.Contains(e.files["aaaaaaaaaaa.comments.html"], fmt.Sprintf("%d of about 4000 comments", report.Count)) {
				t.Error("the page does not say how many comments are missing")
			}
		})
	}
}

// thread returns one comment with replies.
func thread(replies int) string {
	list := `{"comments":[{"id":"a","parent":"root","text":"x"}`
	for i := range replies {
		list += fmt.Sprintf(`,{"id":"a.%d","parent":"a","text":"y"}`, i)
	}
	return list + fmt.Sprintf(`],"comment_count":%d}`, replies+1)
}

func manyComments(count int) string {
	list := strings.Repeat(`{"text":"`+strings.Repeat("a", 90)+`"},`, count)
	return `{"comments":[` + strings.TrimSuffix(list, ",") + fmt.Sprintf(`],"comment_count":%d}`, count)
}

func TestExtrasEndWithTheRun(t *testing.T) {
	for _, extra := range []string{"comments", "chat"} {
		t.Run(extra, func(t *testing.T) {
			e := newExtrasEnv(t)
			ctx, cancel := context.WithCancel(t.Context())
			stop := extrasFetch{during: func(ctx context.Context, _ string) error { cancel(); return ctx.Err() }}
			if extra == "chat" {
				e.chat = stop
			} else {
				e.comments = stop
			}
			rep, err := e.archiver().Archive(ctx, videoURL, extrasOptions())
			if !errors.Is(err, context.Canceled) || len(e.items) != 0 {
				t.Fatalf("Archive = %+v, %v; %d uploads", rep, err, len(e.items))
			}
			if res := rep.Results[0]; res.Status != StatusFailed || !errors.Is(res.Err, context.Canceled) {
				t.Errorf("result = %+v", res)
			}
		})
	}
}

// One video at a time: the next download starts only when everything of the
// previous video is uploaded, verified and deleted.
func TestExtrasKeepVideosInSequence(t *testing.T) {
	e := newExtrasEnv(t)
	rep, err := e.archiver().Archive(t.Context(), channelURL, extrasOptions())
	if err != nil || rep.Count(StatusDone) != 2 {
		t.Fatalf("%+v, %v", rep, err)
	}
	var want []string
	for _, id := range []string{"aaaaaaaaaaa", "bbbbbbbbbbb"} {
		want = append(want, "download "+id, "comments", "chat", "upload youtube-"+id, "verify youtube-"+id)
	}
	if !slices.Equal(e.steps, want) {
		t.Errorf("steps = %q", e.steps)
	}
	if _, there := e.files["bbbbbbbbbbb.comments.html"]; !there {
		t.Error("the second video has no comments")
	}
}

// A bot check for the extras concerns the whole address: the finished video is
// archived, and no other one is started.
func TestExtrasBotCheckStopsTheRun(t *testing.T) {
	e := newExtrasEnv(t)
	e.comments = extrasFetch{err: domain.ErrBotCheck}
	rep, err := e.archiver().Archive(t.Context(), channelURL, extrasOptions())
	if err != nil || !slices.Equal(statuses(rep), []Status{StatusDone, StatusBlocked}) {
		t.Fatalf("%+v, %v", rep, err)
	}
	if !errors.Is(rep.Results[1].Err, domain.ErrBotCheck) || len(e.commentRequests) != 1 || len(e.chatRequests) != 0 {
		t.Errorf("second = %v, steps %q", rep.Results[1].Err, e.steps)
	}
}

// extrasNotifier keeps the jobs it was told about.
type extrasNotifier struct{ jobs []domain.Job }

func (n *extrasNotifier) Progress(context.Context, *domain.Job) error { return nil }
func (n *extrasNotifier) Complete(_ context.Context, job *domain.Job) error {
	n.jobs = append(n.jobs, *job)
	return nil
}

// People delete their profile pictures. That is no reason to look at a job.
func TestExtrasMissingPictureKeepsAJobClean(t *testing.T) {
	d, job := &Dispatcher{}, domain.Job{}
	gone := &ExtraWarning{Extra: ExtraChat, Gap: GapPictures, Pictures: 1, Err: errors.New("HTTP status 404")}
	if d.noteExtras(&job, Result{Warnings: []error{gone}}); job.ErrorKind != "" || job.ErrorMessage != "" {
		t.Errorf("job = %+v", job)
	}
	page := &ExtraWarning{Extra: ExtraChat, Gap: GapPage, Err: domain.ErrNeedsSpace}
	if d.noteExtras(&job, Result{Warnings: []error{gone, page}}); job.ErrorKind != ExtrasIncompleteKind || job.ErrorMessage != page.Error() {
		t.Errorf("job = %+v", job)
	}
}

func TestExtrasOfAQueuedJob(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		t.Run(fmt.Sprintf("bot check %t", blocked), func(t *testing.T) {
			e := newExtrasEnv(t)
			e.makePublic()
			if blocked {
				e.chat = extrasFetch{err: fmt.Errorf("%w: secret-proxy-password\nline", domain.ErrBotCheck)}
			}
			store, notifier := openDispatchStore(t, time.Now), &extrasNotifier{}
			options := extrasOptions()
			var jobs []domain.Job
			for _, url := range []string{videoURL, video2URL} {
				jobs = append(jobs, mustDispatchEnqueue(t, store, domain.Job{URL: url, Options: JobOptions(options)}))
			}
			a := e.archiver()
			d := &Dispatcher{Store: store, Owner: "test", Notifier: notifier, Cooldown: &SiteCooldown{},
				RuntimeFetch:  domain.FetchOptions{Proxy: "http://user:secret-proxy-password@127.0.0.1:1"}, //nolint:gosec // G101: invented
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return a, nil }}
			mustDispatch(t, d)
			first := mustGetJob(t, store, jobs[0].ID)
			if first.State != domain.JobDone || first.Options.Comments != options.Comments || first.Options.Chat != options.Chat {
				t.Errorf("job = %+v", first)
			}
			if _, paused := d.pausedUntil(videoURL); paused != blocked {
				t.Errorf("site paused = %t", paused)
			}
			if len(notifier.jobs) != 1 || notifier.jobs[0].Extras.Comments == nil || (notifier.jobs[0].Extras.Chat == nil) != blocked {
				t.Fatalf("notified about %+v", notifier.jobs)
			}
			wantKind, wantMessage, next := "", "", domain.JobDone
			if blocked {
				wantKind, wantMessage = ExtrasIncompleteKind, "chat replay not archived: blocked by bot check: **** line"
				next = domain.JobQueued
			}
			if first.ErrorKind != wantKind || first.ErrorMessage != wantMessage {
				t.Errorf("problem = %s, %q", first.ErrorKind, first.ErrorMessage)
			}
			mustDispatch(t, d)
			if second := mustGetJob(t, store, jobs[1].ID); second.State != next {
				t.Errorf("the next job of the site is %s (%s), want %s", second.State, second.ErrorKind, next)
			}
		})
	}
}
