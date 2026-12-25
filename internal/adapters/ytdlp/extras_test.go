package ytdlp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	manyRequests = "ERROR: [youtube] jNQXAC9IVRw: Unable to download API page: HTTP Error 429: Too Many Requests\n"
	twoComments  = `{"comments": [{"id": "a"}, {"id": "b"}], "comment_count": 2}` + "\n"
	someComments = `{"comments": [{"id": "a"}]}` + "\n"
	chatLines    = `{"replayChatItemAction":{"actions":[],"videoOffsetTimeMsec":"1"}}` + "\n" + `{"clickTrackingParams":"x"}` + "\n"
)

func fetchComments(t *testing.T, resp fakeResponse, timeout time.Duration) (content string, calls [][]string, err error) {
	t.Helper()
	r, fake := newFake(t, fakeConfig{Default: resp}, Options{ExtraArgs: []string{"--sleep-requests", "1"}})
	path, err := r.Comments(t.Context(), ports.CommentsRequest{
		URL: videoURL, Dir: filepath.Join(t.TempDir(), "new", "dir"), Timeout: timeout,
		Comments: domain.CommentOptions{Mode: domain.CommentsTop, Limit: 70},
	})
	return readFile(t, path), fake.calls(), err
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path) //nolint:gosec // G304: path from the test
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// pageOnly keeps yt-dlp from asking YouTube's player, whose answers the comments do
// not need.
const pageOnly = ";player_client=web,-web_embedded,-web_creator;player_skip=js,configs;skip=hls,dash,translated_subs"

// Without the player, a page that asks for a bot check is only a warning. The run
// must end there, or it would go on asking a site that wants to be left alone.
func TestCommentsStopAtABotCheckOfThePage(t *testing.T) {
	const page = "WARNING: [youtube] Sign in to confirm you\u2019re not a bot. Use --cookies for the authentication\n"
	started := time.Now()
	content, calls, err := fetchComments(t, fakeResponse{Stderr: page, Sleep: "1m",
		Files: map[string]string{commentsFile: twoComments}}, time.Minute)
	if !errors.Is(err, domain.ErrBotCheck) || len(calls) != 1 || time.Since(started) > 30*time.Second {
		t.Fatalf("Comments = %q, %v after %s", content, err, time.Since(started))
	}
	if text := err.Error(); !strings.Contains(text, "Sign in to confirm") || strings.Contains(text, "WARNING") {
		t.Errorf("error = %q", text)
	}
	// A request that yt-dlp repeats by itself is no reason to stop.
	content, _, err = fetchComments(t, fakeResponse{Stderr: "WARNING: [youtube] HTTP Error 429: Too Many Requests. Retrying (1/3)...\n",
		Files: map[string]string{commentsFile: twoComments}}, time.Minute)
	if err != nil || content != twoComments {
		t.Errorf("Comments after a repeated request = %q, %v", content, err)
	}
}

func TestCommentsArguments(t *testing.T) {
	content, calls, err := fetchComments(t, fakeResponse{Files: map[string]string{commentsFile: twoComments}}, time.Minute)
	if err != nil || content != twoComments {
		t.Fatalf("Comments = %q, %v", content, err)
	}
	want := append(commonArgs(), "--quiet", "--skip-download", "--no-playlist", "--write-comments", "--no-write-info-json",
		"--print-to-file", "video:%(.{id,extractor,comments,comment_count})j", "comments.json",
		"--extractor-args", "youtube:raise_incomplete_data=1;comment_sort=top;max_comments=70,all,all,10"+pageOnly,
		"--ignore-no-formats-error", "--ignore-errors", "--sleep-requests", "1", "--", videoURL)
	if len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Fatalf("calls = %q\nwant %q", calls, want)
	}
	args := commentsArgs(domain.CommentOptions{Mode: domain.CommentsAll})
	if !slices.Contains(args, "youtube:raise_incomplete_data=1;comment_sort=new;max_comments=5000,all,all,all"+pageOnly) {
		t.Errorf("args of all comments = %q", args)
	}
}

func TestCommentsFailures(t *testing.T) {
	tests := map[string]struct {
		resp    fakeResponse
		content string
		want    error
	}{
		"bot check in the middle": {fakeResponse{Stderr: manyRequests, Exit: 1,
			Files: map[string]string{commentsFile: someComments}}, someComments, domain.ErrBotCheck},
		"bot check at once": {fakeResponse{Stderr: manyRequests, Exit: 1}, "", domain.ErrBotCheck},
		"unavailable":       {fakeResponse{Stderr: "ERROR: [youtube] x: Video unavailable\n", Exit: 1}, "", domain.ErrUnavailable},
		"nothing written":   {fakeResponse{}, "", domain.ErrIncompleteDownload},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			content, _, err := fetchComments(t, test.resp, 0)
			if content != test.content || !errors.Is(err, test.want) {
				t.Fatalf("Comments = %q, %v", content, err)
			}
		})
	}
}

// yt-dlp ends normally, with a number of comments that looks final, when it lost
// some of them. Only its warnings tell.
func TestCommentsReportSilentLosses(t *testing.T) {
	tests := map[string]struct {
		warning string
		want    error
	}{
		"looping": {"[youtube] Detected YouTube comments looping. Stopping comment extraction  as we probably cannot get any more.",
			domain.ErrIncompleteDownload},
		"lost thread": {"[youtube] Received incomplete data for a comment reply thread and retrying did not help. Ignoring to let other",
			domain.ErrIncompleteDownload},
		"gave up":   {"[youtube] Incomplete data received. Giving up after 3 retries", domain.ErrIncompleteDownload},
		"retried":   {"[youtube] Incomplete data received. Retrying (1/3)...", nil},
		"page data": {"[youtube] Incomplete data received in embedded initial data; re-fetching using API.", nil},
		"unrelated": {"[youtube] jNQXAC9IVRw: Some formats are missing", nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			content, _, err := fetchComments(t, fakeResponse{Stderr: "WARNING: " + test.warning + "\n",
				Files: map[string]string{commentsFile: twoComments}}, time.Minute)
			if content != twoComments || !errors.Is(err, test.want) {
				t.Fatalf("Comments = %q, %v; want %v", content, err, test.want)
			}
		})
	}
	// A real error says more than the warning before it.
	_, _, err := fetchComments(t, fakeResponse{Stderr: "WARNING: Detected YouTube comments looping\n" + manyRequests, Exit: 1,
		Files: map[string]string{commentsFile: someComments}}, 0)
	if !errors.Is(err, domain.ErrBotCheck) {
		t.Errorf("error = %v", err)
	}
}

// The time limit interrupts yt-dlp, which then writes what it has.
func TestCommentsKeepWhatArrivedInTime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there is no signal that asks a process to finish")
	}
	resp := fakeResponse{Sleep: "1m", Interrupted: map[string]string{commentsFile: someComments}}
	started := time.Now()
	content, _, err := fetchComments(t, resp, 500*time.Millisecond)
	if content != someComments || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Comments = %q, %v", content, err)
	}
	if time.Since(started) > 20*time.Second {
		t.Error("the time limit did not end the run")
	}
}

func TestCommentsKillAProcessThatDoesNotFinish(t *testing.T) {
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Sleep: "1m", Deaf: true}}, Options{})
	r.grace = 200 * time.Millisecond
	path, err := r.Comments(t.Context(), ports.CommentsRequest{URL: videoURL, Dir: t.TempDir(), Timeout: 200 * time.Millisecond})
	if path != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Comments = %q, %v", path, err)
	}
}

func TestExtrasReportTheCallersCancellation(t *testing.T) {
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Sleep: "1m"}}, Options{})
	stopped := errors.New("server stops")
	for name, fetch := range map[string]func(context.Context, string) (string, error){
		"comments": func(ctx context.Context, dir string) (string, error) {
			return r.Comments(ctx, ports.CommentsRequest{URL: videoURL, Dir: dir, Timeout: time.Hour})
		},
		"chat": func(ctx context.Context, dir string) (string, error) {
			return r.ChatReplay(ctx, ports.ChatReplayRequest{Dir: dir, Timeout: time.Hour})
		},
	} {
		ctx, cancel := context.WithCancelCause(t.Context())
		time.AfterFunc(200*time.Millisecond, func() { cancel(stopped) })
		if path, err := fetch(ctx, t.TempDir()); path != "" || !errors.Is(err, stopped) {
			t.Errorf("%s = %q, %v", name, path, err)
		}
	}
}

func fetchChat(t *testing.T, resp fakeResponse, timeout time.Duration) (content string, calls [][]string, err error) {
	t.Helper()
	private := t.TempDir()
	r, fake := newFake(t, fakeConfig{Default: resp}, Options{TempDir: private})
	info, err := domain.ParseInfo([]byte(tinyInfo))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path, err := r.ChatReplay(t.Context(), ports.ChatReplayRequest{Info: info, Dir: dir, Timeout: timeout})
	if given := fake.privateFiles("info"); len(given) != 1 || given[0].Content != tinyInfo || filepath.Dir(given[0].Path) != private {
		t.Errorf("metadata for yt-dlp = %+v", given)
	}
	if left, _ := os.ReadDir(private); len(left) != 0 {
		t.Errorf("the metadata stays behind: %v", left)
	}
	// Only what was downloaded may lie in the directory, which is measured.
	if files, _ := os.ReadDir(dir); len(files) > 1 || len(files) == 1 && !strings.HasPrefix(files[0].Name(), chatFile) {
		t.Errorf("files = %v", files)
	}
	return readFile(t, path), fake.calls(), err
}

// The metadata can hold cookies of the site. In the directory of the video it is
// deleted at the next start when this process is killed; in the directory for
// private files it would stay for an hour or more.
func TestChatReplayMetadataGoesWithTheVideo(t *testing.T) {
	private, video := t.TempDir(), t.TempDir()
	r, fake := newFake(t, fakeConfig{Default: fakeResponse{Files: map[string]string{chatFile: chatLines}}}, Options{TempDir: private})
	info, err := domain.ParseInfo([]byte(tinyInfo))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.ChatReplay(t.Context(), ports.ChatReplayRequest{Info: info, Dir: filepath.Join(video, "chat"), VideoDir: video}); err != nil {
		t.Fatal(err)
	}
	given := fake.privateFiles("info")
	if len(given) != 1 || given[0].Content != tinyInfo || filepath.Dir(given[0].Path) != video || !strings.HasPrefix(filepath.Base(given[0].Path), ".") {
		t.Errorf("metadata for yt-dlp = %+v, want a hidden file in %s", given, video)
	}
	if left, _ := os.ReadDir(video); len(left) != 1 {
		t.Errorf("the metadata stays behind: %v", left)
	}
}

func TestChatReplayArguments(t *testing.T) {
	content, calls, err := fetchChat(t, fakeResponse{Files: map[string]string{chatFile: chatLines}}, time.Minute)
	if err != nil || content != chatLines {
		t.Fatalf("ChatReplay = %q, %v", content, err)
	}
	want := append(commonArgs(), "--quiet", "--skip-download", "--no-playlist",
		"--write-subs", "--sub-langs", "live_chat", "--retries", "20", "--fragment-retries", "20", "--ignore-errors",
		"-o", "chat.%(ext)s", "--load-info-json", argValue(calls[0], "--load-info-json"), "--", videoURL)
	if len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Fatalf("calls = %q\nwant %q", calls, want)
	}
}

// The metadata holds signed addresses and the server's own address, so a copy
// that a killed process left behind is deleted.
func TestChatReplayMetadataIsAPrivateFile(t *testing.T) {
	r, _ := newFake(t, fakeConfig{}, Options{TempDir: t.TempDir()})
	left := filepath.Join(r.opts.TempDir, "yt2aorg-info-1.json")
	if err := os.WriteFile(left, []byte(tinyInfo), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * leftoverAge)
	if err := os.Chtimes(left, old, old); err != nil {
		t.Fatal(err)
	}
	r.removeLeftovers()
	if existingFile(left) != "" {
		t.Error("old metadata stays behind")
	}
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r, fake := newFake(t, fakeConfig{}, Options{TempDir: blocked})
	if path, err := r.ChatReplay(t.Context(), ports.ChatReplayRequest{Dir: t.TempDir()}); err == nil || path != "" || len(fake.calls()) != 0 {
		t.Errorf("without a private file: %q, %v, %d calls", path, err, len(fake.calls()))
	}
}

func TestChatReplayKeepsCompleteLines(t *testing.T) {
	refused := "ERROR: [download] Got error: HTTP Error 403: Forbidden. Giving up after 20 retries\n"
	limited := "ERROR: [download] Got error: HTTP Error 429: Too Many Requests. Giving up after 20 retries\n"
	part := func(content string) map[string]string { return map[string]string{chatFile + ".part": content} }
	tests := map[string]struct {
		resp    fakeResponse
		content string
		want    error
		notWant error
	}{
		"gave up silently":     {fakeResponse{Files: part(chatLines + `{"replay`)}, chatLines, domain.ErrIncompleteDownload, nil},
		"nothing at all":       {fakeResponse{}, "", domain.ErrIncompleteDownload, nil},
		"empty part":           {fakeResponse{Files: part("")}, "", domain.ErrIncompleteDownload, nil},
		"half a line":          {fakeResponse{Files: part(`{"replay`)}, "", domain.ErrIncompleteDownload, nil},
		"refused at once":      {fakeResponse{Files: part(""), Stderr: refused, Exit: 1}, "", domain.ErrBotCheck, nil},
		"refused later":        {fakeResponse{Files: part(chatLines), Stderr: refused, Exit: 1}, chatLines, domain.ErrIncompleteDownload, domain.ErrBotCheck},
		"rate-limited later":   {fakeResponse{Files: part(chatLines), Stderr: limited, Exit: 1}, chatLines, domain.ErrBotCheck, nil},
		"longer than a buffer": {fakeResponse{Files: part(strings.Repeat("x", 300_000) + "\n" + "y")}, strings.Repeat("x", 300_000) + "\n", domain.ErrIncompleteDownload, nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			content, _, err := fetchChat(t, test.resp, 0)
			if content != test.content || !errors.Is(err, test.want) {
				t.Fatalf("ChatReplay = %.80q, %v", content, err)
			}
			if test.notWant != nil && errors.Is(err, test.notWant) {
				t.Fatalf("error %v must not be %v", err, test.notWant)
			}
		})
	}
}

func TestChatReplayKeepsWhatArrivedInTime(t *testing.T) {
	resp := fakeResponse{Sleep: "1m", Files: map[string]string{chatFile + ".part": chatLines + "{"}}
	content, _, err := fetchChat(t, resp, 700*time.Millisecond)
	if content != chatLines || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ChatReplay = %q, %v", content, err)
	}
}

func TestCompleteLinesLooksOnlyAtTheEnd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat")
	if err := os.WriteFile(path, append([]byte("a\n"), make([]byte, maxChatLine+10)...), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path) //nolint:gosec // G304: path from the test
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if size, err := completeLines(file); err != nil || size != 0 {
		t.Fatalf("completeLines = %d, %v; a line without end must not be kept", size, err)
	}
}

func TestExtrasNeedADirectory(t *testing.T) {
	r, _ := newFake(t, fakeConfig{}, Options{})
	taken := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(taken, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Comments(t.Context(), ports.CommentsRequest{URL: videoURL, Dir: taken}); err == nil {
		t.Error("Comments wrote into a file")
	}
	if _, err := r.ChatReplay(t.Context(), ports.ChatReplayRequest{Dir: taken}); err == nil {
		t.Error("ChatReplay wrote into a file")
	}
}
