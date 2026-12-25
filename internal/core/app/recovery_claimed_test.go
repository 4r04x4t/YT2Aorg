package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// blockedAt gives the job the state in which version 0.1 left it: that version
// sent these files, kept no record of them and was then stopped.
func (r *recovery) blockedAt(files map[string]string) domain.Job {
	r.t.Helper()
	for name, body := range files {
		r.site.add(recoveryVideo+name, body)
	}
	r.editJobs(`state = 'blocked', error_kind = 'item_ownership_unverified', identifier = '` + recoveryItem + `'`)
	return r.stored()
}

// claim does what `yt2aorg jobs retry --item-is-mine` does.
func (r *recovery) claim(job domain.Job) {
	r.t.Helper()
	store := r.openStore()
	defer func() { _ = store.Close() }()
	if err := store.RetryOwnItem(r.t.Context(), job.ID, job.Identifier, r.cfg.Clock); err != nil {
		r.t.Fatal(err)
	}
}

func (r *recovery) names() []string { return slices.Sorted(maps.Keys(r.site.files())) }

func itemFiles(suffixes ...string) []string {
	var names []string
	for _, suffix := range suffixes {
		names = append(names, recoveryVideo+suffix)
	}
	return names
}

// Version 0.1 sent the files in the order of their names, so an item of a job
// with `streams: separate` can hold the video and lack the sound. One stream
// must not pass for the whole video.
func TestClaimedItemGetsTheMissingStream(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.separateStreams()
	r.claim(r.blockedAt(map[string]string{".description": "the same for everybody", ".f1.webm": "video old"}))
	r.requireArchived(r.settle())
	if r.site.files()[recoveryVideo+".f1.webm"] != "video old" {
		t.Error("the stream that was there was sent again")
	}
}

func TestClaimedItemWithOtherStreamsNeedsTheUser(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.separateStreams()
	r.cfg.Media = ".mp4"
	r.claim(r.blockedAt(map[string]string{".f1.webm": "video old"}))
	job := r.settle()
	requireKind(t, job, domain.JobBlocked, "other_streams")
	if !slices.Equal(r.names(), itemFiles(".f1.webm")) {
		t.Fatalf("item holds %v", r.names())
	}
}

// Two streams are video and sound, whatever the site delivers by now.
func TestClaimedItemWithBothStreamsGetsOnlySideFiles(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.separateStreams()
	r.cfg.Media = ".mp4"
	r.claim(r.blockedAt(map[string]string{
		".f1.webm": "video old", ".f2.m4a": "audio old", ".info.json": `{"attempt":"old"}`}))
	requireKind(t, r.settle(), domain.JobDone, "")
	files := r.site.files()
	want := itemFiles(".description", ".f1.webm", ".f2.m4a", ".info.json", ".webp")
	if !slices.Equal(r.names(), want) || files[recoveryVideo+".info.json"] != `{"attempt":"old"}` {
		t.Fatalf("item holds %v", files)
	}
}

// The archive needs longer than the verify timeout to list the video. A claimed
// job waits for it like every other one and does not send it a second time.
func TestClaimedUploadIsAwaited(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*recovery){
		"same files":      func(*recovery) {},
		"other container": func(r *recovery) { r.cfg.Media, r.cfg.Image = ".mp4", ".jpg" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRecovery(t)
			r.claim(r.blockedAt(map[string]string{".description": "the same for everybody"}))
			r.site.configure(func(s *archiveSite) { s.mediaLag = time.Hour })
			requireKind(t, r.runOnce(), domain.JobQueued, "upload_pending")
			change(r)
			r.requireArchived(r.settle())
			// The item has the same description already.
			if r.downloads != 1 || len(r.site.uploads()) != 3 {
				t.Fatalf("downloads = %d, uploads = %v", r.downloads, r.site.uploads())
			}
		})
	}
}

// `jobs add --fill-incomplete` completes an item that another run left behind.
// The job did not create it, so after an interruption it asks the user, and
// goes on when the user has answered.
func TestInterruptedFillNeedsTheUser(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.site.add(recoveryVideo+".description", "the same for everybody")
	r.editOptions(`json_set(options, '$.fill_incomplete', json('true'))`)
	r.cutOff(".webm", false)
	job := r.settle()
	requireKind(t, job, domain.JobBlocked, "item_ownership_unverified")
	r.claim(job)
	r.requireArchived(r.settle())
}

// The server is killed at every step while it completes a claimed item, the
// archive lists files late, and the site then delivers another container.
func TestKilledServerFinishesAClaimedItem(t *testing.T) {
	t.Parallel()
	claimed := func(t *testing.T) *recovery {
		r := newRecovery(t)
		r.claim(r.blockedAt(map[string]string{".description": "the same for everybody"}))
		return r
	}
	total, killed := runUntilKilled(t, claimed(t).cfg)
	if killed || total < 30 {
		t.Fatalf("undisturbed run: %d steps, killed=%t", total, killed)
	}
	for at := int64(1); at <= total; at++ {
		t.Run(fmt.Sprintf("step %d", at), func(t *testing.T) {
			t.Parallel()
			r := claimed(t)
			r.site.configure(func(s *archiveSite) { s.lag, s.mediaLag = 2*time.Minute, 8*time.Minute })
			r.cfg.KillAt = at
			runUntilKilled(t, r.cfg)
			r.cfg.KillAt = 0
			r.cfg.Media, r.cfg.Image = ".mp4", ".jpg"
			r.requireFinished()
			sent := slices.DeleteFunc(r.site.uploads(), func(name string) bool { return !strings.HasSuffix(name, ".webm") })
			if len(sent) > 1 {
				t.Errorf("the video was sent %d times", len(sent))
			}
		})
	}
}
