package ytdlp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Each run for a site keeps the pause of rate_limit.sleep_requests, whatever it
// fetches. yt-dlp itself never pauses before its first request.
func TestRunsForOneSiteKeepTheirDistance(t *testing.T) {
	const gap = 400 * time.Millisecond
	info := domain.Info{ID: "jNQXAC9IVRw", Extractor: "youtube", WebpageURL: videoURL, Raw: []byte(tinyInfo)}
	answer := downloadedVideo()
	answer.Files[commentsFile] = twoComments
	answer.Files[chatFile] = chatLines
	r, _ := newFake(t, fakeConfig{Default: answer}, Options{SleepRequests: gap})
	probeAnswer, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, Options{SleepRequests: gap})
	probeAnswer.opts.Pace.note("youtube.com")
	started := time.Now()
	if _, err := probeAnswer.Probe(t.Context(), "https://youtu.be/jNQXAC9IVRw", domain.FetchOptions{}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took < gap {
		t.Errorf("a lookup came %s after the last run, want %s", took, gap)
	}
	for name, run := range map[string]func() error{
		"download": func() error {
			_, err := r.Download(t.Context(), videoURL, t.TempDir(), domain.FetchOptions{})
			return err
		},
		"probed download": func() error {
			_, err := r.DownloadProbed(t.Context(), videoURL, info, t.TempDir(), domain.FetchOptions{})
			return err
		},
		"comments": func() error {
			dir := t.TempDir()
			_, err := r.Comments(t.Context(), ports.CommentsRequest{URL: videoURL, Dir: dir})
			return err
		},
	} {
		r.opts.Pace.note("youtube.com")
		started := time.Now()
		if err := run(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if took := time.Since(started); took < gap {
			t.Errorf("%s came %s after the last run, want %s", name, took, gap)
		}
	}
	// Another site does not wait, and a longer pause of the job counts.
	if wait := r.opts.Pace.reserve("vimeo.com", time.Hour); wait != 0 {
		t.Errorf("another site waits %s", wait)
	}
	if r.gap(time.Minute) != time.Minute || r.gap(0) != gap {
		t.Errorf("pauses = %s and %s", r.gap(time.Minute), r.gap(0))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.Probe(ctx, videoURL, domain.FetchOptions{SleepRequests: time.Hour}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled while waiting = %v", err)
	}
}

// The end of a run counts, not only its beginning: a download can take hours.
func TestPaceCountsFromTheEndOfARun(t *testing.T) {
	var p Pace
	end, err := p.begin(t.Context(), videoURL, 0)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	ended := time.Now()
	end()
	left := p.reserve("youtube.com", time.Hour)
	if since := time.Since(ended); left < time.Hour-since {
		t.Errorf("the next run may start in %s, %s after the end of the last one", left, since)
	}
}

func TestPaceSeparatesRunsThatStartTogether(t *testing.T) {
	const gap = 150 * time.Millisecond
	var p Pace
	began := make(chan time.Time, 3)
	for range 3 {
		go func() {
			if _, err := p.begin(context.Background(), "https://www.youtube.com/x", gap); err == nil {
				began <- time.Now()
			}
		}()
	}
	first, second, third := <-began, <-began, <-began
	if second.Sub(first) < gap-20*time.Millisecond || third.Sub(second) < gap-20*time.Millisecond {
		t.Errorf("starts after %s and %s, want %s between them", second.Sub(first), third.Sub(second), gap)
	}
	if end, err := p.begin(t.Context(), "https://vimeo.com/1", time.Hour); err != nil {
		t.Errorf("another site: %v", err)
	} else {
		end()
	}
}

func probedInfo(t *testing.T, raw string) domain.Info {
	t.Helper()
	info, err := domain.ParseInfo([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// The download starts from what the lookup has just returned, so the site gets no
// second request for the page and the player.
func TestDownloadProbedLoadsTheMetadata(t *testing.T) {
	r, fake := newFake(t, fakeConfig{Default: downloadedVideo()}, Options{TempDir: t.TempDir()})
	dir := t.TempDir()
	dl, err := r.DownloadProbed(t.Context(), videoURL, probedInfo(t, tinyInfo), dir, domain.FetchOptions{})
	if err != nil || len(dl.Files) != 2 || dl.Info.ID != "jNQXAC9IVRw" {
		t.Fatalf("DownloadProbed = %+v, %v", dl, err)
	}
	calls, loaded := fake.calls(), fake.privateFiles("info")
	if len(calls) != 1 || len(loaded) != 1 || loaded[0].Content != tinyInfo {
		t.Fatalf("calls = %q, loaded %+v", calls, loaded)
	}
	assertNoEntries(t, r.opts.TempDir)
	// A killed run leaves it in the directory of the video, which the next run
	// deletes. It is hidden there, so it is no file of the item.
	if path := loaded[0].Path; filepath.Dir(path) != dir || !strings.HasPrefix(filepath.Base(path), ".") {
		t.Errorf("the metadata was in %s, want a hidden file in %s", path, dir)
	}
	if hidden, err := filepath.Glob(filepath.Join(dir, ".*")); err != nil || len(hidden) != 0 {
		t.Errorf("left in the directory of the video: %v, %v", hidden, err)
	}
	// A document that cannot be loaded is no reason to fail.
	broken := probedInfo(t, tinyInfo)
	broken.Raw = nil
	if _, err := r.DownloadProbed(t.Context(), videoURL, broken, t.TempDir(), domain.FetchOptions{}); err != nil {
		t.Errorf("without a document: %v", err)
	}
	if got := fake.privateFiles("info"); len(got) != 1 {
		t.Errorf("loaded %d documents, want 1", len(got))
	}
}

func TestDownloadProbedReadsThePageAgain(t *testing.T) {
	const forbidden = "ERROR: unable to download video data: HTTP Error 403: Forbidden\n"
	tests := map[string]struct {
		first fakeResponse
		runs  int
		want  error
	}{
		"expired link":    {fakeResponse{Stderr: forbidden, Exit: 1, Stdout: selectedReport("jNQXAC9IVRw.webm")}, 2, nil},
		"unknown failure": {fakeResponse{Stderr: "ERROR: [generic] Unable to open\n", Exit: 1}, 2, nil},
		"bot check":       {fakeResponse{Stderr: "ERROR: Sign in to confirm you're not a bot\n", Exit: 1}, 1, domain.ErrBotCheck},
		"rate limit":      {fakeResponse{Stderr: "ERROR: unable to download video data: HTTP Error 429: Too Many Requests\n", Exit: 1}, 1, domain.ErrBotCheck},
		"media had begun": {fakeResponse{Stderr: forbidden, Exit: 1, Stdout: selectedReport("jNQXAC9IVRw.webm") + mediaProgress}, 1, domain.ErrBotCheck},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			test.first.Files = map[string]string{"jNQXAC9IVRw.info.json": tinyInfo, "jNQXAC9IVRw.webp": "old"}
			whole := downloadedVideo()
			r, fake := newFake(t, fakeConfig{Default: whole, Loaded: &test.first}, Options{})
			dir := t.TempDir()
			lock := filepath.Join(dir, ".owner.lock")
			if err := os.WriteFile(lock, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			dl, err := r.DownloadProbed(t.Context(), videoURL, probedInfo(t, tinyInfo), dir, domain.FetchOptions{})
			if _, lost := os.Stat(lock); lost != nil {
				t.Errorf("the lock file of the directory's owner is gone: %v", lost)
			}
			if !errors.Is(err, test.want) || (test.want == nil) != (err == nil) || len(fake.calls()) != test.runs {
				t.Fatalf("DownloadProbed = %v after %d runs, want %v after %d", err, len(fake.calls()), test.want, test.runs)
			}
			if err != nil {
				return
			}
			for _, file := range dl.Files {
				if filepath.Ext(file.Name) == ".webp" {
					t.Error("a file of the first try is part of the download")
				}
			}
		})
	}
}

// Separate streams must not inherit what described both of them together.
func TestLoadableDropsTheChoiceOfTheLookup(t *testing.T) {
	const doc = `{"id":"a","ext":"webm","filesize_approx":900,"acodec":"opus","formats":[{"format_id":"1"}],"title":"T"}`
	if got, err := loadable([]byte(doc), domain.StreamsMux); err != nil || string(got) != doc {
		t.Errorf("mux: %s, %v", got, err)
	}
	const want = `{"formats":[{"format_id":"1"}],"id":"a","title":"T"}`
	if got, err := loadable([]byte(doc), domain.StreamsSeparate); err != nil || string(got) != want {
		t.Errorf("separate: %s, %v", got, err)
	}
	// Without a list, the document itself is the only format.
	const single = `{"id":"a","ext":"mp4","url":"https://cdn.example/a.mp4"}`
	if got, err := loadable([]byte(single), domain.StreamsSeparate); err != nil || string(got) != single {
		t.Errorf("single format: %s, %v", got, err)
	}
	if _, err := loadable([]byte("[1]"), domain.StreamsMux); err == nil {
		t.Error("a list was accepted as metadata")
	}
}
