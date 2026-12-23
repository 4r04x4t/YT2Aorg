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
)

func newChatSetup(t *testing.T, chat fakeChat) *liveSetup {
	t.Helper()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 5}}, []fakeRun{{Fragments: 5}})
	setup.request.Chat = domain.ChatMessages
	setup.site.Probes[0].Chat = true
	setup.site.Chat = chat
	return setup
}

func (s *liveSetup) chat() string {
	s.t.Helper()
	data, err := os.ReadFile(filepath.Join(s.request.Dir, "video.live_chat.json"))
	if err != nil {
		s.t.Fatal(err)
	}
	return string(data)
}

// yt-dlp downloads a live chat before the video and until the stream ends, so
// it runs on its own and may not hold up the video.
func TestRecordKeepsTheChatNextToTheVideo(t *testing.T) {
	t.Parallel()
	setup := newChatSetup(t, fakeChat{Lines: []string{`{"n":1}`, `{"n":2}`, `{"cut`}, Stall: "10m"})
	setup.limits.chatGrace = 500 * time.Millisecond
	result := setup.mustRecord()
	setup.checkTaken(10)
	want := domain.File{Name: "video.live_chat.json", Path: filepath.Join(setup.request.Dir, "video.live_chat.json"), Size: 16}
	if !result.Ended || !slices.Equal(result.Files, []domain.File{want}) {
		t.Errorf("result = %+v", result)
	}
	if chat := setup.chat(); chat != "{\"n\":1}\n{\"n\":2}\n" {
		t.Errorf("chat = %q, want the complete lines", chat)
	}
	for _, call := range setup.downloads() {
		if slices.Contains(call.Args, "--write-subs") {
			t.Errorf("the video download also fetches the chat: %q", call.Args)
		}
	}
	if chats := setup.callsWith("yt-dlp", "--write-subs"); len(chats) != 1 || !slices.Contains(chats[0].Args, "--skip-download") {
		t.Errorf("chat processes = %+v", chats)
	}
}

func TestRecordSurvivesAFailedChat(t *testing.T) {
	t.Parallel()
	setup := newChatSetup(t, fakeChat{Lines: []string{`{"n":1}`, ""}, Exit: 1, Error: "chat is broken"})
	setup.site.Formats[exactFormat(liveVideoID)] = fakeFormat{Kinds: []string{"video"}, Fragment: 2, Runs: []fakeRun{quiet(5)}}
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown || len(result.Files) != 1 {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(10)
	if chat := setup.chat(); !strings.HasPrefix(chat, "{\"n\":1}\n") {
		t.Errorf("chat = %q", chat)
	}
}

// A long stream may lose its chat connection many times. Only failures that
// follow each other quickly end the capture.
func TestRecordRestartsAChatThatWorkedForAWhile(t *testing.T) {
	t.Parallel()
	for name, steady := range map[string]time.Duration{"worked": time.Nanosecond, "broken": time.Hour} {
		t.Run(name, func(t *testing.T) {
			setup := newChatSetup(t, fakeChat{Lines: []string{`{"n":1}`, ""}, Exit: 1, Error: "connection reset"})
			setup.limits.chatSteady = steady
			long := []fakeRun{{Fragments: 5, Stall: "5s"}}
			setup.site.Formats[exactFormat(liveVideoID)] = fakeFormat{Kinds: []string{"video"}, Fragment: 2, Runs: long}
			setup.site.Formats[exactFormat(liveAudioID)] = fakeFormat{Kinds: []string{"audio"}, Fragment: 2, Runs: long}
			setup.mustRecord()
			captures := len(setup.callsWith("yt-dlp", "--write-subs"))
			if name == "worked" && captures <= chatFailures || name == "broken" && captures != chatFailures {
				t.Errorf("the chat was captured %d times", captures)
			}
		})
	}
}

func TestRecordWithoutChat(t *testing.T) {
	t.Parallel()
	setup := newChatSetup(t, fakeChat{})
	setup.site.Probes[0].Chat = false // wanted, but the site has none
	if result := setup.mustRecord(); !result.Ended || result.Files != nil {
		t.Errorf("result = %+v", result)
	}
	setup = newChatSetup(t, fakeChat{})
	setup.request.Chat = domain.ChatOff
	setup.mustRecord()
	if chats := setup.callsWith("yt-dlp", "--write-subs"); len(chats) != 0 {
		t.Errorf("chat was fetched although it is off: %+v", chats)
	}
}

// The chat of a cancelled run and of a killed run both belong to the stream.
func TestRecordContinuesTheChatFile(t *testing.T) {
	goroutines := runtime.NumGoroutine()
	setup := newChatSetup(t, fakeChat{Lines: []string{`{"run":2}`, `{"cu`}, Stall: "10m"})
	setup.site.Formats[exactFormat(liveVideoID)] = fakeFormat{
		Kinds: []string{"video"}, Fragment: 2, Runs: []fakeRun{{Fragments: 5000, Delay: "20ms"}, {Fragments: 60}},
	}
	setup.site.Formats[exactFormat(liveAudioID)] = fakeFormat{
		Kinds: []string{"audio"}, Fragment: 2, Runs: []fakeRun{{Fragments: 5000, Delay: "20ms"}, {Fragments: 60}},
	}
	killed := filepath.Join(setup.request.Dir, "work-old", chatDir, "yt-dlp-1", "data")
	if err := os.MkdirAll(killed, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(killed, chatFile), []byte("{\"run\":1}\n{\"cu"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	setup.take = func(context.Context, domain.LiveSegment) error {
		if len(setup.callsWith("yt-dlp", "--write-subs")) > 0 {
			cancel()
		}
		return nil
	}
	if _, err := setup.record(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	setup.checkNothingLeft(goroutines)
	setup.take = nil
	setup.site.Chat = fakeChat{Lines: []string{`{"run":3}`, ""}}
	setup.site.Probes = []fakeProbe{{Status: "is_live", Release: liveBegan.Unix(), Formats: separateFormats(), Chat: true}, liveProbe("post_live")}
	setup.site.Dir = t.TempDir()
	setup.site.Formats[exactFormat(liveVideoID)] = fakeFormat{Kinds: []string{"video"}, Fragment: 2, Runs: []fakeRun{{Fragments: 5000}}}
	setup.site.Formats[exactFormat(liveAudioID)] = fakeFormat{Kinds: []string{"audio"}, Fragment: 2, Runs: []fakeRun{{Fragments: 5000}}}
	setup.request.SegmentDuration = time.Hour
	if result := setup.mustRecord(); len(result.Files) != 1 {
		t.Errorf("result = %+v", result)
	}
	if chat := setup.chat(); chat != "{\"run\":1}\n{\"run\":2}\n{\"run\":3}\n" {
		t.Errorf("chat = %q", chat)
	}
}

func TestCollectLiveFilesRefusesAnythingButAFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if files, err := collectLiveFiles(dir, "video"); files != nil || err != nil {
		t.Errorf("empty directory: %v, %v", files, err)
	}
	path := filepath.Join(dir, "video.live_chat.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := collectLiveFiles(dir, "video"); err == nil {
		t.Error("a directory was taken for the chat")
	}
}

// After a restart the stream may be over. Its replay is complete, so it takes
// the place of the first part instead of repeating it.
func TestRecordPrefersTheCompleteReplay(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		chat fakeChat
		want string
	}{
		"complete": {fakeChat{Lines: []string{`{"all":1}`, `{"all":2}`, ""}}, "{\"all\":1}\n{\"all\":2}\n"},
		"failed":   {fakeChat{Lines: []string{`{"all":1}`, ""}, Exit: 1, Error: "chat is broken"}, "{\"part\":1}\n"},
		"none":     {fakeChat{}, "{\"part\":1}\n"},
	} {
		t.Run(name, func(t *testing.T) {
			setup := newChatSetup(t, tc.chat)
			ended := liveProbe("post_live")
			ended.Chat = true
			setup.site.Probes = []fakeProbe{ended}
			if err := os.WriteFile(filepath.Join(setup.request.Dir, "video.live_chat.json"), []byte("{\"part\":1}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			setup.mustRecord()
			if chat := setup.chat(); chat != tc.want {
				t.Errorf("chat = %q, want %q", chat, tc.want)
			}
			if chats := setup.callsWith("yt-dlp", "--match-filters"); len(chats) != 0 {
				t.Errorf("the replay was skipped: %q", chats[0].Args)
			}
		})
	}
}
