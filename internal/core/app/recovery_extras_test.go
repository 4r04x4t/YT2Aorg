package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// talkFetcher sends comments and a chat replay, or chatErr.
type talkFetcher struct {
	chatErr  error
	requests int
}

func (f *talkFetcher) write(dir, content string) (string, error) {
	f.requests++
	path := filepath.Join(dir, "raw")
	return path, os.WriteFile(path, []byte(content), 0o600)
}

func (f *talkFetcher) Comments(_ context.Context, request ports.CommentsRequest) (string, error) {
	return f.write(request.Dir, threeComments)
}

func (f *talkFetcher) ChatReplay(_ context.Context, request ports.ChatReplayRequest) (string, error) {
	if f.chatErr != nil {
		f.requests++
		return "", f.chatErr
	}
	return f.write(request.Dir, oneChatEvent)
}

// newTalkRecovery is a recovery whose video has comments and a chat replay.
func newTalkRecovery(t *testing.T) (*recovery, *talkFetcher, *extrasNotifier) {
	t.Helper()
	r, fetcher, notifier := newRecovery(t), &talkFetcher{}, &extrasNotifier{}
	r.cfg.Talk = true
	r.editOptions(`json_set(options, '$.chat', 'messages', '$.comments', json('{"mode":"all"}'))`)
	r.adjust = func(w *worker) {
		w.archiver.Extras = &ExtrasPipeline{Fetcher: fetcher, Chat: &livechat.Processor{}, Timeout: time.Minute}
		w.Notifier = notifier
	}
	return r, fetcher, notifier
}

func (r *recovery) requireTalk(job domain.Job) {
	r.t.Helper()
	want := itemFiles(".comments.html", ".description", ".info.json", ".live_chat.html", ".live_chat.json", ".webm", ".webp")
	if job.State != domain.JobDone || !slices.Equal(r.names(), want) {
		r.t.Fatalf("job = %s %q %q; item holds %v, want %v", job.State, job.ErrorKind, job.ErrorMessage, r.names(), want)
	}
}

// Comments and the chat belong to the item, so an interrupted upload with them
// is recognised and finished like any other, and still reports them.
func TestInterruptedUploadWithExtrasIsFinished(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{".info.json", ".comments.html", ".live_chat.json", ".webm"} {
		for _, arrived := range []bool{false, true} {
			r, _, notifier := newTalkRecovery(t)
			r.cutOff(suffix, arrived)
			job := r.settle()
			r.requireTalk(job)
			if job.ErrorKind != "" || len(notifier.jobs) != 1 || notifier.jobs[0].Extras.Comments == nil || notifier.jobs[0].Extras.Chat == nil {
				t.Errorf("%s, arrived %t: %q, told %+v", suffix, arrived, job.ErrorKind, notifier.jobs)
			}
		}
	}
}

// archive.org needs hours to list the upload. The run that finds it complete
// did not fetch anything itself, but the user still learns what the item holds
// and what it lacks, and a bot check pauses the site at once.
func TestAwaitedUploadReportsItsExtras(t *testing.T) {
	t.Parallel()
	r, fetcher, notifier := newTalkRecovery(t)
	fetcher.chatErr = fmt.Errorf("%w: through http://bob:hunter2@proxy.example:1", domain.ErrBotCheck)
	r.site.configure(func(s *archiveSite) { s.mediaLag = 3 * time.Hour })
	var first *worker
	extras := r.adjust
	r.adjust = func(w *worker) {
		extras(w)
		w.RuntimeFetch.Proxy = "http://bob:hunter2@proxy.example:1" // #nosec G101 -- invented
		if first == nil {
			first = w
		}
	}
	waiting := r.runOnce()
	requireKind(t, waiting, domain.JobQueued, "upload_pending")
	if stored, err := json.Marshal(waiting); err != nil || strings.Contains(string(stored), "hunter2") {
		t.Errorf("the queue holds the password of the proxy: %s, %v", stored, err)
	}
	if _, paused := first.pausedUntil(videoURL); !paused {
		t.Error("the site is not paused although it asked for a bot check")
	}
	job := r.settle()
	requireKind(t, job, domain.JobDone, ExtrasIncompleteKind)
	if want := "chat replay not archived: blocked by bot check: through ****"; job.ErrorMessage != want {
		t.Errorf("message = %q, want %q", job.ErrorMessage, want)
	}
	if fetcher.requests != 2 || r.downloads != 1 {
		t.Errorf("%d requests for extras and %d downloads, want 2 and 1", fetcher.requests, r.downloads)
	}
	if len(notifier.jobs) != 1 || notifier.jobs[0].Extras.Comments == nil || notifier.jobs[0].Extras.Comments.Count != 3 {
		t.Errorf("told %+v", notifier.jobs)
	}
}
