package twitchchat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// sitePage is the number of messages in one answer, as seen on the real site.
const sitePage = 59

// query is one request of the chat.
type query struct {
	Operation string `json:"operationName"`
	Query     string `json:"query"`
	Variables struct {
		Video  string  `json:"videoID"`
		Second *int    `json:"contentOffsetSeconds"`
		Cursor *string `json:"cursor"`
	} `json:"variables"`
	Extensions struct {
		Persisted struct {
			Version int    `json:"version"`
			Hash    string `json:"sha256Hash"`
		} `json:"persistedQuery"`
	} `json:"extensions"`
}

// answer is what the site sends instead of a page. The zero value stands for
// the page.
type answer struct {
	status int
	header map[string]string
	body   string
}

// fakeSite answers like Twitch: pages by cursor, and by a second of the video, where
// a page begins early messages before that second.
type fakeSite struct {
	// sessions opens stored logins; nil means that nobody can.
	sessions ports.SessionFiles
	*httptest.Server
	t       *testing.T
	seconds []int // of every message
	early   int
	// instead, when set, may answer the nth request, counted from 1.
	instead func(n int, q query) *answer

	mu      sync.Mutex
	queries []query
	headers []http.Header
	waits   []time.Duration
}

func newSite(t *testing.T, seconds []int) *fakeSite {
	t.Helper()
	s := &fakeSite{t: t, seconds: seconds}
	s.Server = httptest.NewServer(s)
	t.Cleanup(s.Close)
	return s
}

// evenly returns the seconds of count messages, perSecond in each.
func evenly(count, perSecond int) []int {
	seconds := make([]int, count)
	for i := range seconds {
		seconds[i] = i / perSecond
	}
	return seconds
}

// edge is the nth message as the site sends it. Its text has every kind of
// character that a careless copy would change.
func edge(n, second int) string {
	return fmt.Sprintf(`{"cursor":"c%d","node":{"id":"m%d","commenter":{"id":"7","login":"viewer_%d","displayName":"Viewer_%d","__typename":"User"},`+
		`"contentOffsetSeconds":%d,"createdAt":"2026-12-16T19:04:45.862Z","message":{"fragments":[{"emote":null,"text":"%d: \u003cb\u003e <i> \/ & \"é\" 😀","__typename":"VideoCommentMessageFragment"}],`+
		`"userBadges":[],"userColor":null,"__typename":"VideoCommentMessage"},"__typename":"VideoComment"},"__typename":"VideoCommentEdge"}`,
		n, n, n%500, n%500, second, n)
}

// lines are the lines of a chat file that holds the messages from first to last.
func (s *fakeSite) lines(first, last int) string {
	var all strings.Builder
	for n := first; n < last; n++ {
		all.WriteString(edge(n, s.seconds[n]) + "\n")
	}
	return all.String()
}

func pageOf(edges []string, more bool) string {
	return fmt.Sprintf(`[{"data":{"video":{"id":"1","comments":{"edges":[%s],"pageInfo":{"hasNextPage":%t,"hasPreviousPage":true}}}},"extensions":{"requestID":"REQUEST-NUMBER"}}]`,
		strings.Join(edges, ",\n  "), more)
}

func errorOf(message string) *answer {
	return &answer{body: `[{"errors":[{"message":"` + message + `","path":["video","comments"]}],"data":{"video":{"comments":null}},"extensions":{"requestID":"REQUEST-NUMBER"}}]`}
}

func (s *fakeSite) page(q query) string {
	first := 0
	if q.Variables.Cursor != nil {
		n, err := strconv.Atoi(strings.TrimPrefix(*q.Variables.Cursor, "c"))
		if err != nil {
			s.t.Errorf("cursor %q", *q.Variables.Cursor)
		}
		first = n + 1
	} else if second := *q.Variables.Second; second > 0 {
		first, _ = slices.BinarySearch(s.seconds, second)
		first = max(first-s.early, 0)
	}
	last := min(first+sitePage, len(s.seconds))
	var edges []string
	for n := first; n < last; n++ {
		edges = append(edges, edge(n, s.seconds[n]))
	}
	return pageOf(edges, last < len(s.seconds))
}

func (s *fakeSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	var batch []query
	if err == nil {
		err = json.Unmarshal(body, &batch)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil || len(batch) != 1 || r.Method != http.MethodPost {
		s.t.Errorf("%s request %q: %v", r.Method, body, err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	q := batch[0]
	s.queries, s.headers = append(s.queries, q), append(s.headers, r.Header.Clone())
	if (q.Variables.Second == nil) == (q.Variables.Cursor == nil) {
		s.t.Errorf("request %s asks for a second and a cursor, or for neither", body)
	}
	if s.instead != nil {
		if a := s.instead(len(s.queries), q); a != nil {
			for name, value := range a.header {
				w.Header().Set(name, value)
			}
			w.WriteHeader(max(a.status, http.StatusOK))
			_, _ = io.WriteString(w, a.body)
			return
		}
	}
	_, _ = io.WriteString(w, s.page(q))
}

// wait notes the pauses instead of making them.
func (s *fakeSite) wait(ctx context.Context, pause time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waits = append(s.waits, pause)
	return ctx.Err()
}

// longWaits are the pauses that are not those between two pages.
func (s *fakeSite) longWaits() []time.Duration {
	return slices.DeleteFunc(slices.Clone(s.waits), func(pause time.Duration) bool { return pause == pagePause })
}

func (s *fakeSite) fetcher() *Fetcher {
	f := New(Options{Endpoint: s.URL, Wait: s.wait})
	f.UseSessions(s.sessions)
	return f
}

func videoInfo() domain.Info {
	return domain.Info{ID: "v2960555530", DisplayID: "2960555530", Extractor: "twitch:vod", LiveStatus: "was_live", Duration: 5436}
}

// fetch returns the content of the chat file, "" without one.
func (s *fakeSite) fetch(t *testing.T, change func(*ports.ChatReplayRequest)) (string, error) {
	t.Helper()
	request := ports.ChatReplayRequest{Info: videoInfo(), Dir: filepath.Join(t.TempDir(), "chat")}
	if change != nil {
		change(&request)
	}
	path, err := s.fetcher().ChatReplay(t.Context(), request)
	return readChat(t, request.Dir, path), err
}

// readChat reads the file that a fetch returned. The directory must hold nothing
// else, because its size counts as the size of the chat.
func readChat(t *testing.T, dir, path string) string {
	t.Helper()
	there, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if path == "" {
		if len(there) != 0 {
			t.Errorf("no path, but the directory holds %v", there)
		}
		return ""
	}
	if len(there) != 1 || filepath.Join(dir, there[0].Name()) != path || there[0].Name() != "chat.live_chat.json" {
		t.Errorf("path %s, directory %v", path, there)
	}
	data, err := os.ReadFile(path) // #nosec G304 -- file of this test
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// sameChat compares long files without printing them.
func sameChat(t *testing.T, got, want string) {
	t.Helper()
	if got == want {
		return
	}
	gotLines, wantLines := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := range min(len(gotLines), len(wantLines)) {
		if gotLines[i] != wantLines[i] {
			t.Fatalf("line %d of %d (want %d):\n got %.300s\nwant %.300s", i+1, len(gotLines)-1, len(wantLines)-1, gotLines[i], wantLines[i])
		}
	}
	t.Fatalf("%d lines, want %d", len(gotLines)-1, len(wantLines)-1)
}
