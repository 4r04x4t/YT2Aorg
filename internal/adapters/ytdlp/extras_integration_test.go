//go:build integration

package ytdlp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// These tests run the real yt-dlp with a test extractor against a server on
// the loopback interface. They need no network, and a dead proxy makes sure
// that nothing leaves the machine:
//
//	go test -tags integration -run IntegrationExtras ./internal/adapters/ytdlp/

const commentsPerPage = 3

// extrasSite is a page with a video, its comments and its chat replay.
type extrasSite struct {
	*httptest.Server
	comments int // how many there are
	disabled bool
	chat     int            // chat events; 0 means that there is no replay
	status   map[string]int // answers with this status instead, by path
	delay    time.Duration  // before every page of comments but the first
	chatEnds int            // after this event come answers without data; 0 means never
	latest   func() string  // the ID of the video that /latest leads to

	mu       sync.Mutex
	requests []string
}

func newExtrasSite(t *testing.T) *extrasSite {
	t.Helper()
	site := &extrasSite{status: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, _ *http.Request) {
		site.answer(w, map[string]any{"chat": site.chat > 0, "total": 1200})
	})
	mux.HandleFunc("GET /newest", func(w http.ResponseWriter, _ *http.Request) {
		site.answer(w, map[string]any{"id": site.latest()})
	})
	mux.HandleFunc("GET /media.mp4", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, 5000)) })
	mux.HandleFunc("GET /comments/{page}", site.serveComments)
	mux.HandleFunc("GET /chatpage", site.serveChatPage)
	mux.HandleFunc("GET /live_chat_replay", func(w http.ResponseWriter, _ *http.Request) { site.serveChat(w, 1) })
	mux.HandleFunc("POST /youtubei/", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Continuation string `json:"continuation"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		event, _ := strconv.Atoi(request.Continuation)
		site.serveChat(w, event)
	})
	site.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		site.mu.Lock()
		site.requests = append(site.requests, r.URL.Path)
		site.mu.Unlock()
		if status := site.status[r.URL.Path]; status != 0 {
			http.Error(w, http.StatusText(status), status)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(site.Close)
	return site
}

func (s *extrasSite) answer(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func (s *extrasSite) serveComments(w http.ResponseWriter, r *http.Request) {
	if s.disabled {
		s.answer(w, map[string]any{"disabled": true})
		return
	}
	page, _ := strconv.Atoi(r.PathValue("page"))
	if page > 0 {
		time.Sleep(s.delay)
	}
	first := page * commentsPerPage
	comments := []string{}
	for i := first; i < min(first+commentsPerPage, s.comments); i++ {
		// Half an emoji, a direction override and markup, as JSON escapes.
		comments = append(comments, fmt.Sprintf(`{"id":"c%d","parent":"root","author":"@v","like_count":null,`+
			`"text":"%s %d \ud83d \u202e<script>\u05d0 \ud83d\ude00"}`, i, r.URL.Query().Get("sort"), i))
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"comments":[%s],"more":%t}`, strings.Join(comments, ","), first+commentsPerPage < s.comments) //nolint:gosec // G705: JSON of a test server
}

func (s *extrasSite) serveChatPage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	_, _ = w.Write([]byte(`<html><script>var ytInitialData = {"contents":{"twoColumnWatchNextResults":{"conversationBar":` +
		`{"liveChatRenderer":{"continuations":[{"reloadContinuationData":{"continuation":"0"}}]}}}}};</script>` +
		`<script>ytcfg.set({"INNERTUBE_API_KEY":"key","INNERTUBE_CONTEXT":{"client":{"clientName":"WEB","clientVersion":"1"}}});</script></html>`))
}

func (s *extrasSite) serveChat(w http.ResponseWriter, event int) {
	if status := s.status["event "+strconv.Itoa(event)]; status != 0 {
		http.Error(w, http.StatusText(status), status)
		return
	}
	if s.chatEnds > 0 && event > s.chatEnds {
		s.answer(w, map[string]any{"responseContext": map[string]any{}})
		return
	}
	chat := map[string]any{"actions": []any{map[string]any{"replayChatItemAction": map[string]any{
		"videoOffsetTimeMsec": strconv.Itoa(event * 1000),
		"actions": []any{map[string]any{"addChatItemAction": map[string]any{"item": map[string]any{
			"liveChatTextMessageRenderer": map[string]any{
				"message":    map[string]any{"runs": []any{map[string]any{"text": fmt.Sprintf("event %d", event)}}},
				"authorName": map[string]any{"simpleText": "@viewer"}, "authorExternalChannelId": "UCviewer",
			}}}}},
	}}}}
	if event < s.chat {
		chat["continuations"] = []any{map[string]any{"liveChatReplayContinuationData": map[string]any{"continuation": strconv.Itoa(event + 1)}}}
	}
	s.answer(w, map[string]any{"continuationContents": map[string]any{"liveChatContinuation": chat}})
}

// count returns the number of requests whose path starts with prefix.
func (s *extrasSite) count(prefix string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, path := range s.requests {
		if strings.HasPrefix(path, prefix) {
			n++
		}
	}
	return n
}

// extrasRunner returns a runner that knows the test extractor and cannot reach
// anything but the loopback interface.
func extrasRunner(t *testing.T) *Runner {
	t.Helper()
	plugins, err := filepath.Abs(filepath.Join("testdata", "extras_plugins"))
	if err != nil {
		t.Fatal(err)
	}
	r := realRunner(t, Options{
		ExtraArgs: []string{"--plugin-dirs", plugins, "--extractor-retries", "0", "--fragment-retries", "1"},
		Env: []string{"HTTP_PROXY=http://127.0.0.1:9", "HTTPS_PROXY=http://127.0.0.1:9", "ALL_PROXY=http://127.0.0.1:9",
			"NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1"},
	})
	if _, err := exec.LookPath(r.opts.Binary); err != nil {
		t.Skip("yt-dlp is not installed")
	}
	return r
}

type fetchedComments struct {
	ID, Extractor string
	Comments      []struct{ ID, Text string } `json:"comments"`
	Count         *int                        `json:"comment_count"`
}

func (s *extrasSite) fetchComments(t *testing.T, options domain.CommentOptions, timeout time.Duration) (doc fetchedComments, err error) {
	t.Helper()
	path, err := extrasRunner(t).Comments(t.Context(), ports.CommentsRequest{
		URL: s.URL + "/watch/video-1", Dir: t.TempDir(), Comments: options, Timeout: timeout})
	if content := readFile(t, path); content != "" {
		if err := json.Unmarshal([]byte(content), &doc); err != nil {
			t.Fatalf("yt-dlp wrote %q: %v", content, err)
		}
	}
	return doc, err
}

func TestIntegrationExtrasComments(t *testing.T) {
	site := newExtrasSite(t)
	site.comments = 8
	doc, err := site.fetchComments(t, domain.CommentOptions{Mode: domain.CommentsAll}, time.Minute)
	if err != nil || len(doc.Comments) != 8 || doc.Count == nil || *doc.Count != 8 {
		t.Fatalf("all comments = %+v, %v", doc, err)
	}
	if doc.ID != "video-1" || doc.Extractor != "fakeextras" {
		t.Errorf("the comments belong to %q of %q", doc.ID, doc.Extractor)
	}
	if got, want := doc.Comments[7].Text, "new 7 \ufffd \u202e<script>\u05d0 😀"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	doc, err = site.fetchComments(t, domain.CommentOptions{Mode: domain.CommentsTop, Limit: 5}, time.Minute)
	if err != nil || len(doc.Comments) != 5 || !strings.HasPrefix(doc.Comments[0].Text, "top 0") {
		t.Fatalf("top comments = %+v, %v", doc, err)
	}
	if site.count("/media") != 0 || site.count("/chat") != 0 {
		t.Error("fetching comments downloaded something else")
	}
}

// yt-dlp's own YouTube code must understand the arguments, and every way in which
// it loses comments must be recognised.
func TestIntegrationExtrasYouTubeComments(t *testing.T) {
	const all, top = domain.CommentsAll, domain.CommentsTop
	tests := []struct {
		problem string
		options domain.CommentOptions
		ids     string
		counted bool
		want    error
	}{
		{"none", domain.CommentOptions{Mode: all}, "new1 " + replyIDs("new1", 12) + "new2 new3 new4", true, nil},
		{"none", domain.CommentOptions{Mode: top}, "top1 " + replyIDs("top1", domain.TopReplies) + "top2 top3 top4", true, nil},
		{"none", domain.CommentOptions{Mode: all, Limit: 3}, "new1 " + replyIDs("new1", 2), true, nil},
		{"looping", domain.CommentOptions{Mode: all}, "new1 " + replyIDs("new1", 12) + "new2", true, domain.ErrIncompleteDownload},
		{"thread", domain.CommentOptions{Mode: all}, "new1 new2 new3 new4", true, domain.ErrIncompleteDownload},
	}
	for _, test := range tests {
		t.Run(test.problem, func(t *testing.T) {
			doc, err := fetchTube(t, test.problem, test.options)
			if !errors.Is(err, test.want) || doc.idList() != strings.TrimSpace(test.ids) || (doc.Count != nil) != test.counted {
				t.Fatalf("comments = %s, count %v, %v", doc.idList(), doc.Count, err)
			}
		})
	}
	// A page without data is an error, so that the list has no final number.
	for problem, ids := range map[string]string{"page": "new1 " + replyIDs("new1", 12) + "new2", "nothing": ""} {
		if doc, err := fetchTube(t, problem, domain.CommentOptions{Mode: all}); err == nil || doc.idList() != ids || doc.Count != nil {
			t.Errorf("%s: comments = %s, count %v, %v", problem, doc.idList(), doc.Count, err)
		}
	}
}

func replyIDs(parent string, count int) string {
	var ids strings.Builder
	for i := range count {
		_, _ = fmt.Fprintf(&ids, "%s.%d ", parent, i)
	}
	return ids.String()
}

func (d fetchedComments) idList() string {
	var ids []string
	for _, comment := range d.Comments {
		ids = append(ids, comment.ID)
	}
	return strings.Join(ids, " ")
}

func fetchTube(t *testing.T, problem string, options domain.CommentOptions) (doc fetchedComments, err error) {
	t.Helper()
	// No server listens here: the extractor makes all answers itself.
	path, err := extrasRunner(t).Comments(t.Context(), ports.CommentsRequest{
		URL: "http://127.0.0.1:9/tube/" + problem, Dir: t.TempDir(), Comments: options, Timeout: time.Minute})
	if jsonErr := json.Unmarshal([]byte(readFile(t, path)), &doc); jsonErr != nil {
		t.Fatalf("no comments file: %v, %v", jsonErr, err)
	}
	return doc, err
}

func TestIntegrationExtrasCommentsTurnedOff(t *testing.T) {
	site := newExtrasSite(t)
	site.disabled = true
	if doc, err := site.fetchComments(t, domain.CommentOptions{Mode: domain.CommentsAll}, 0); err != nil || doc.Comments != nil || doc.Count != nil {
		t.Fatalf("comments = %+v, %v", doc, err)
	}
}

func TestIntegrationExtrasCommentsBotCheck(t *testing.T) {
	site := newExtrasSite(t)
	site.comments = 9
	site.status["/comments/1"] = http.StatusTooManyRequests
	doc, err := site.fetchComments(t, domain.CommentOptions{Mode: domain.CommentsAll}, time.Minute)
	if !errors.Is(err, domain.ErrBotCheck) || len(doc.Comments) != 3 || doc.Count != nil {
		t.Fatalf("comments = %+v, %v", doc, err)
	}
	site.status["/state"] = http.StatusTooManyRequests
	if doc, err := site.fetchComments(t, domain.CommentOptions{Mode: domain.CommentsAll}, time.Minute); !errors.Is(err, domain.ErrBotCheck) || doc.Comments != nil {
		t.Fatalf("comments = %+v, %v", doc, err)
	}
}

func TestIntegrationExtrasCommentsTimeLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there is no signal that asks a process to finish")
	}
	site := newExtrasSite(t)
	site.comments, site.delay = 1000, 4*time.Second
	doc, err := site.fetchComments(t, domain.CommentOptions{Mode: domain.CommentsAll}, 6*time.Second)
	if !errors.Is(err, context.DeadlineExceeded) || len(doc.Comments) < 3 || doc.Count != nil {
		t.Fatalf("comments = %+v, %v", doc, err)
	}
}

// The chat is fetched with the metadata of a real download, without a second
// extraction.
func TestIntegrationExtrasChatReplay(t *testing.T) {
	tests := map[string]struct {
		event, status int
		lines         int
		want          error
	}{
		"complete":        {0, 0, 5, nil},
		"refused later":   {4, http.StatusForbidden, 3, domain.ErrIncompleteDownload},
		"rate-limited":    {4, http.StatusTooManyRequests, 3, domain.ErrBotCheck},
		"refused at once": {1, http.StatusForbidden, 0, domain.ErrBotCheck},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			site := newExtrasSite(t)
			site.chat = 5
			site.status["event "+strconv.Itoa(test.event)] = test.status
			r := extrasRunner(t)
			dl, err := r.Download(t.Context(), site.URL+"/watch/video-1", t.TempDir(), domain.FetchOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if site.count("/chatpage") != 0 {
				t.Fatal("the download itself must not fetch the chat")
			}
			path, err := r.ChatReplay(t.Context(), ports.ChatReplayRequest{Info: dl.Info, Dir: t.TempDir(), Timeout: time.Minute})
			if !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
			content := readFile(t, path)
			if got := strings.Count(content, "\n"); got != test.lines {
				t.Errorf("%d lines, want %d: %s", got, test.lines, content)
			}
			if site.count("/state") != 1 || site.count("/media") != 1 {
				t.Errorf("the video was looked up again: %q", site.requests)
			}
		})
	}
}
