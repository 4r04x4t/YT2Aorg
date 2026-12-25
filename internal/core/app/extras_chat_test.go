package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
)

// chatOf returns a chat replay with one message of each author.
func chatOf(authors int) string {
	var replay strings.Builder
	for i := range authors {
		_, _ = strings.NewReplacer("UCviewer", fmt.Sprintf("UC%06d", i), "com/a", fmt.Sprintf("com/%d", i)).WriteString(&replay, oneChatEvent)
	}
	return replay.String()
}

func TestExtrasBoundThePictureRequests(t *testing.T) {
	refused := errors.New("HTTP status 429")
	tests := map[string]struct {
		authors  int
		answer   func(request int) ([]byte, error)
		requests int
		warning  string
		minor    bool
	}{
		"refused": {300, func(int) ([]byte, error) { return nil, refused }, maxPictureFailures,
			"chat replay without 300 profile pictures: 5 profile pictures in a row could not be fetched", false},
		"refused later": {30, func(n int) ([]byte, error) {
			if n > 10 {
				return nil, refused
			}
			return []byte("picture"), nil
		}, 15, "chat replay without 20 profile pictures: ", false},
		"some are gone": {30, func(n int) ([]byte, error) {
			if n%3 == 0 {
				return nil, refused
			}
			return []byte("picture"), nil
		}, 30, "chat replay without 10 profile pictures: ", true},
		"many authors": {maxPictures + 5, func(int) ([]byte, error) { return []byte("picture"), nil }, maxPictures,
			"chat replay without 5 profile pictures: no more than 2000 profile pictures and 32 MB of them", true},
		"large pictures": {40, func(int) ([]byte, error) { return make([]byte, 1<<20), nil }, 32,
			"chat replay without 8 profile pictures: ", true},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			e := newExtrasEnv(t)
			e.chat.content = chatOf(test.authors)
			e.avatar = test.answer
			opts := extrasOptions()
			opts.Comments = domain.CommentOptions{}
			res := e.run(e.archiver(), opts)
			if e.avatarRequests != test.requests {
				t.Errorf("%d requests, want %d", e.avatarRequests, test.requests)
			}
			var warning *ExtraWarning
			if len(res.Warnings) != 1 || !errors.As(res.Warnings[0], &warning) || !strings.HasPrefix(warning.Error(), test.warning) || warning.minor() != test.minor {
				t.Fatalf("warnings = %v", res.Warnings)
			}
			if res.Extras.Chat == nil || res.Extras.Chat.Incomplete || !res.Extras.Chat.Page || res.Extras.Chat.MissingPictures != warning.Pictures {
				t.Errorf("chat = %+v", res.Extras.Chat)
			}
		})
	}
}

func TestExtrasPicturesNeedAFetcherAndTime(t *testing.T) {
	e := newExtrasEnv(t)
	opts := extrasOptions()
	opts.Comments = domain.CommentOptions{}
	a := e.archiver()
	a.Extras.Chat.AvatarFetcher = nil
	if res := e.run(a, opts); len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0].Error(), "not supported here") {
		t.Errorf("without a fetcher: %v", res.Warnings)
	}
	e = newExtrasEnv(t)
	a = e.archiver()
	a.Extras.Timeout = 50 * time.Millisecond
	e.chat.content = chatOf(3)
	e.avatarDuring = func(ctx context.Context) { <-ctx.Done() } // the time is over
	var warning *ExtraWarning
	if res := e.run(a, opts); len(res.Warnings) != 1 || !errors.As(res.Warnings[0], &warning) || warning.Pictures != 2 || warning.minor() {
		t.Errorf("without time: %v", res.Warnings)
	}
}

// A busy stream has hundreds of thousands of events. Its page is made while the
// finished video waits for its upload, so running out of memory would lose it.
func TestExtrasRenderALargeChatInLittleMemory(t *testing.T) {
	const events, authors, allowed = 10_000, 500, 32 << 20
	dir := t.TempDir()
	raw := domain.File{Name: "raw", Path: filepath.Join(dir, "raw")}
	file, err := os.Create(raw.Path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range events {
		if _, err := strings.NewReplacer("UCviewer", fmt.Sprintf("UC%06d", i%authors)).WriteString(file, oneChatEvent); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	peak := heapPeak(func() {
		pictures := pictureFetcher{}
		rendered, missing, err := pictures.render(t.Context(), livechat.Processor{AvatarFetcher: largePictures{}}, raw, "x", domain.ChatMessagesAndAvatars)
		if err != nil || missing != 0 || len(rendered.Files) != 2 || rendered.Files[0].Size > 4_000*authors*4/3+400*events {
			t.Errorf("rendered = %+v, %d missing, %v", rendered, missing, err)
		}
	})
	if peak > allowed {
		t.Errorf("rendering %d events needs %d MB", events, peak>>20)
	}
}

type largePictures struct{}

func (largePictures) Fetch(context.Context, string) ([]byte, string, error) {
	return make([]byte, 4_000), "image/png", nil
}

// heapPeak returns by how much the live heap grew at most while work ran.
func heapPeak(work func()) uint64 {
	live := func() uint64 {
		var stats runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&stats)
		return stats.HeapAlloc
	}
	before, peak := live(), uint64(0)
	ended, sampled := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(sampled)
		for {
			peak = max(peak, live())
			select {
			case <-ended:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	work()
	close(ended)
	<-sampled
	return peak - min(peak, before)
}

func TestChatReportFindsTheLastEvent(t *testing.T) {
	event := func(offset string) string {
		return `{"replayChatItemAction":{"actions":[],"videoOffsetTimeMsec":` + offset + "}}\n"
	}
	tests := map[string]struct {
		content string
		lines   int
		last    time.Duration
	}{
		"empty":                {"", 0, 0},
		"no positions":         {"{}\n[]\nnonsense\n", 3, 0},
		"others at the end":    {event(`"5000"`) + event(`"61000"`) + "{\"clickTrackingParams\":\"x\"}\n", 3, 61 * time.Second},
		"before the start":     {event(`"-5000"`), 1, 0},
		"not a number":         {event(`"5000"`) + event(`"soon"`) + event(`7`), 3, 5 * time.Second},
		"longer than the tail": {strings.Repeat(event(`"1000"`), 20_000) + event(`"9000"`), 20_001, 9 * time.Second},
		"one endless line":     {event(`"1000"`) + strings.Repeat("x", 2*chatTail), 1, 0},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "chat")
			if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			report, err := chatReport(path, domain.Info{Duration: 90.5})
			if want := (domain.ChatReport{Lines: test.lines, Last: test.last, Length: 90500 * time.Millisecond}); err != nil || report != want {
				t.Fatalf("report = %+v, %v; want %+v", report, err, want)
			}
		})
	}
	for _, path := range []string{filepath.Join(t.TempDir(), "missing"), t.TempDir()} {
		if _, err := chatReport(path, domain.Info{}); err == nil {
			t.Errorf("%s was read", path)
		}
	}
}
