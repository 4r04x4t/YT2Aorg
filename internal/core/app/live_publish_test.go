package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Verify of the test archive fails the test when it is asked for a file that
// was never sent, because the real one waits half an hour for it.
func TestLiveFilesAreUploadedWithoutWaiting(t *testing.T) {
	b := newLiveBench(t)
	b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
		result, err := segments("one", "two")(r)
		result.Files = r.chat(chatLine)
		return result, err
	})
	result := b.run(Options{})
	b.want(result, StatusDone, nil)
	if len(b.waits) != 0 {
		t.Fatalf("waited %v although nothing failed", b.waits)
	}
	if got := b.archive.items[liveID]; got[segmentName(1)] != "one" || got[segmentName(2)] != "two" ||
		got["live1.live_chat.json"] != chatLine || got["live1.live_chat.html"] == "" {
		t.Fatalf("item = %v", got)
	}
	if !result.MadeProgress {
		t.Error("uploaded segments are not reported as progress")
	}
}

const chatLine = `{"replayChatItemAction":{"actions":[{"addChatItemAction":{"item":{"liveChatTextMessageRenderer":` +
	`{"message":{"runs":[{"text":"hi"}]},"authorName":{"simpleText":"A"},"authorExternalChannelId":"UCa",` +
	`"authorPhoto":{"thumbnails":[{"url":"https://chat.example/a"}]}}}}}]}}`

func TestLiveRecordingSurvivesTemporaryFailures(t *testing.T) {
	broken := errors.New("HTTP 503 SlowDown")
	for _, tc := range []struct {
		name    string
		prepare func(*liveBench)
		uploads int
		appends int
	}{
		{name: "upload", uploads: 4, prepare: func(b *liveBench) {
			b.archive.fails["upload"] = []error{broken, broken, broken}
		}},
		{name: "append", uploads: 1, appends: 3, prepare: func(b *liveBench) {
			b.archive.fails["append"] = []error{broken, broken}
		}},
		{name: "check before the upload", uploads: 1, prepare: func(b *liveBench) {
			b.archive.fails["present"] = []error{broken, nil, broken}
		}},
		{name: "search for the item", uploads: 1, prepare: func(b *liveBench) {
			b.archive.fails["find"] = []error{nil, broken}
		}},
		{name: "verification does not send the file again", uploads: 1, prepare: func(b *liveBench) {
			b.archive.fails["verify"] = []error{broken, broken}
		}},
		{name: "slow listing does not send the file again", uploads: 1, prepare: func(b *liveBench) {
			b.archive.unlisted = 4
		}},
		{name: "access check", uploads: 1, prepare: func(b *liveBench) {
			b.site.answers = []siteAnswer{running(), refused(broken), running(), refused(broken), running()}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newLiveBench(t)
			tc.prepare(b)
			b.recorder.plays(segments("one", "two"))
			b.want(b.run(Options{}), StatusDone, nil)
			b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
			if len(b.recorder.requests) != 1 {
				t.Errorf("recorded %d times", len(b.recorder.requests))
			}
			if len(b.waits) == 0 || len(b.warnings) != len(b.waits) {
				t.Errorf("waits = %v, warnings = %v; want one warning per wait", b.waits, b.warnings)
			}
			if u, a := b.archive.count("upload"), b.archive.count("append"); u != tc.uploads || a != max(tc.appends, 1) {
				t.Errorf("uploads = %d, appends = %d; want %d and %d", u, a, tc.uploads, max(tc.appends, 1))
			}
		})
	}
}

// A recording must keep up with the stream, whatever the archive does: the
// next segment is due after one segment length.
// A file that never appears in the listing costs one question per segment and
// does not keep the others from being checked and deleted.
// Hours later an accepted file that is still missing is sent again, but not
// after every restart.
func TestLiveRunEndsWithItsContext(t *testing.T) {
	b := newLiveBench(t)
	ctx, cancel := context.WithCancel(t.Context())
	b.onWait = cancel
	b.archive.fails["append"] = []error{errors.New("HTTP 503 SlowDown")}
	b.recorder.plays(segments("one", "two"))
	report, err := b.runner().ArchiveMany(ctx, []string{liveURL}, Options{})
	// The error tells the dispatcher that a stop is not a failed attempt.
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation", err)
	}
	if len(report.Results) != 1 || report.Results[0].Status != StatusFailed || !report.Results[0].MadeProgress {
		t.Fatalf("report = %+v", report)
	}
	if len(b.waits) != 1 || b.localFiles()[segmentName(2)] != "two" {
		t.Fatalf("waits = %v, files = %v", b.waits, b.localFiles())
	}

	b.onWait = nil
	b.recorder.plays(segments("three"))
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two", segmentName(3): "three"})
}

func TestLiveJobNeverTouchesAnItemItDidNotCreate(t *testing.T) {
	for _, tc := range []struct {
		name    string
		item    domain.ExistingItem
		content map[string]string
		fill    bool
		wantErr error
		appends int
		uploads int
	}{
		{name: "same name with footage", item: domain.ExistingItem{Identifier: liveID, HasMedia: true}},
		{name: "same name without footage", item: domain.ExistingItem{Identifier: liveID}},
		{name: "other name", item: domain.ExistingItem{Identifier: "somebody-elses-item", HasMedia: true}},
		{name: "same name with the same file", item: domain.ExistingItem{Identifier: liveID, HasMedia: true},
			content: map[string]string{segmentName(1): "mine"}},
		{name: "footage appeared although an empty item was to be filled", fill: true,
			item: domain.ExistingItem{Identifier: liveID, HasMedia: true}},
		{name: "user asked to fill it", fill: true, appends: 1,
			item: domain.ExistingItem{Identifier: liveID}, content: map[string]string{}},
		{name: "own item next to an incomplete one", fill: true, uploads: 1,
			item: domain.ExistingItem{Identifier: "somebody-elses-item"}},
		{name: "same file name with other content", fill: true, wantErr: domain.ErrRemoteFileDiffers,
			item: domain.ExistingItem{Identifier: liveID}, content: map[string]string{segmentName(1): "foreign"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newLiveBench(t)
			// The item appears after the job has checked the archive.
			b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
				b.archive.foreign = &tc.item
				if tc.content != nil {
					b.archive.items[tc.item.Identifier] = tc.content
				}
				return segments("mine")(r)
			})
			result := b.run(Options{FillIncomplete: tc.fill})
			if tc.appends+tc.uploads > 0 {
				b.want(result, StatusDone, nil)
			} else {
				b.want(result, StatusBlocked, domain.ErrItemOwnershipUnverified)
				if tc.wantErr != nil && !errors.Is(result.Err, tc.wantErr) {
					t.Errorf("error = %v, want %v", result.Err, tc.wantErr)
				}
				if got := b.localFiles(); got[segmentName(1)] != "mine" {
					t.Errorf("local files = %v, want the recording", got)
				}
				if result.ItemURL != "" || result.MadeProgress {
					t.Errorf("result claims somebody else's item: %+v", result)
				}
			}
			if a, u := b.archive.count("append"), b.archive.count("upload"); a != tc.appends || u != tc.uploads {
				t.Errorf("appends = %d, uploads = %d; want %d and %d", a, u, tc.appends, tc.uploads)
			}
			if len(b.waits) != 0 {
				t.Errorf("waited %v for an answer that does not change", b.waits)
			}
		})
	}
}

// The archive may also notice other content only while it takes the file.
func TestLiveUploadRefusedForOtherContentIsNotRepeated(t *testing.T) {
	b := newLiveBench(t)
	b.archive.fails["append"] = []error{domain.ErrRemoteFileDiffers}
	b.recorder.plays(segments("one", "two"))
	b.want(b.run(Options{}), StatusBlocked, domain.ErrItemOwnershipUnverified)
	if len(b.waits) != 0 || b.localFiles()[segmentName(2)] != "two" {
		t.Errorf("waits = %v, local files = %v", b.waits, b.localFiles())
	}
}

// Somebody may add footage to an item while the job tries to fill it.
func TestLiveFillStopsWhenFootageAppears(t *testing.T) {
	b := newLiveBench(t)
	b.archive.foreign = &domain.ExistingItem{Identifier: liveID}
	b.archive.items[liveID] = map[string]string{}
	b.archive.fails["append"] = []error{errors.New("HTTP 503 SlowDown")}
	b.onWait = func() {
		b.archive.foreign.HasMedia = true
		b.archive.items[liveID]["owner.mkv"] = "foreign"
	}
	b.recorder.plays(segments("one"))
	b.want(b.run(Options{FillIncomplete: true}), StatusBlocked, domain.ErrItemOwnershipUnverified)
	b.wantArchived(map[string]string{"owner.mkv": "foreign"})
	if b.localFiles()[segmentName(1)] != "one" {
		t.Errorf("local files = %v, want the recording", b.localFiles())
	}
}

func TestLiveJobRecognizesItsOwnItemAfterACrash(t *testing.T) {
	reset, stopped := errors.New("connection reset"), errors.New("server stopped")
	t.Run("the first segment is listed", func(t *testing.T) {
		b := newLiveBench(t)
		b.tries = 1
		b.archive.fails["verify"] = []error{reset}
		b.recorder.plays(interrupted(stopped, "one"), segments("two"))
		b.want(b.run(Options{}), StatusFailed, stopped)
		b.want(b.run(Options{}), StatusDone, nil)
		if got := b.archive.count("upload") + b.archive.count("append"); got != 2 {
			t.Errorf("sent %d files, want each segment once", got)
		}
	})
	t.Run("the first segment is not listed yet", func(t *testing.T) {
		b := newLiveBench(t)
		b.tries = 1
		b.archive.unlisted = 2
		b.recorder.plays(interrupted(stopped, "one"), segments("two"))
		b.want(b.run(Options{}), StatusFailed, stopped)
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
	})
	t.Run("the answer to the creating upload is lost", func(t *testing.T) {
		b := newLiveBench(t)
		b.recorder.plays(segments("one"))
		b.archive.fails["upload"] = []error{reset}
		b.onWait = func() {
			// archive.org has created the item and lists the file later.
			b.archive.items[liveID] = map[string]string{}
			if len(b.waits) == 3 {
				b.archive.items[liveID][segmentName(1)] = "one"
			}
		}
		b.want(b.run(Options{}), StatusDone, nil)
		if u, a := b.archive.count("upload"), b.archive.count("append"); u != 1 || a != 0 {
			t.Errorf("uploads = %d, appends = %d; want no second write into an unproved item", u, a)
		}
	})
	t.Run("the file never appears", func(t *testing.T) {
		b := newLiveBench(t)
		b.recorder.plays(segments("one"))
		b.archive.fails["upload"] = []error{reset}
		b.onWait = func() { b.archive.items[liveID] = map[string]string{} }
		b.want(b.run(Options{}), StatusBlocked, domain.ErrItemOwnershipUnverified)
		if got := b.archive.count("append"); got != 0 {
			t.Errorf("wrote %d times into an unproved item", got)
		}
	})
}

func TestLiveRepeatedSequenceKeepsBothRecordings(t *testing.T) {
	deliver := func(content, name string) func(*recording) (ports.LiveRecordResult, error) {
		return func(r *recording) (ports.LiveRecordResult, error) {
			if err := r.deliver(1, "first"); err != nil {
				return ports.LiveRecordResult{}, err
			}
			return ports.LiveRecordResult{Ended: true}, r.deliverFile(1, r.write(name, content))
		}
	}
	for _, tc := range []struct {
		name, content, file string
		same                bool
	}{
		{name: "other size", content: "different footage", file: segmentName(1)},
		{name: "same size", content: "other", file: segmentName(1)},
		{name: "other name", content: "first", file: "live1-again.mkv"},
		{name: "same file", content: "first", file: segmentName(1), same: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newLiveBench(t)
			b.recorder.plays(deliver(tc.content, tc.file))
			result := b.run(Options{})
			if tc.same {
				b.want(result, StatusDone, nil)
				return
			}
			if result.Status != StatusFailed {
				t.Fatalf("result = %+v, want a failure", result)
			}
			if got := b.localFiles()[tc.file]; got != tc.content {
				t.Fatalf("the second recording was deleted; local files = %v", b.localFiles())
			}
			b.wantArchived(map[string]string{segmentName(1): "first"})
		})
	}
}

func TestLiveRepeatedSequenceDoesNotReplaceAWaitingSegment(t *testing.T) {
	broken := errors.New("HTTP 503 SlowDown")
	for _, name := range []string{segmentName(1), "live1-again.mkv"} {
		b := newLiveBench(t)
		b.tries = 1
		b.archive.fails["upload"] = []error{broken}
		b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
			if err := r.deliver(1, "first"); err != nil {
				return ports.LiveRecordResult{}, err
			}
			return ports.LiveRecordResult{Ended: true}, r.deliverFile(1, r.write(name, "other"))
		})
		if result := b.run(Options{}); result.Status != StatusFailed {
			t.Fatalf("%s: result = %+v, want a failure", name, result)
		}
		first, err := os.ReadFile(filepath.Join(b.dir(), liveHeldDir, segmentName(1)))
		if err != nil || string(first) != "first" {
			t.Errorf("%s: first recording = %q, %v", name, first, err)
		}
		second, err := os.ReadFile(filepath.Join(b.dir(), name)) // #nosec G304 -- test directory
		if err != nil || string(second) != "other" {
			t.Errorf("%s: second recording = %q, %v", name, second, err)
		}
	}
}

func TestLiveErrorOfTheArchiveIsNoBotCheck(t *testing.T) {
	// A recorder that is stopped because of a segment reads yt-dlp's old retry
	// notices and may take them for a bot check.
	misled := func(r *recording) (ports.LiveRecordResult, error) {
		_, err := segments("one")(r)
		return ports.LiveRecordResult{}, errors.Join(err, domain.ErrBotCheck)
	}
	b := newLiveBench(t)
	b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
		b.archive.foreign = &domain.ExistingItem{Identifier: liveID, HasMedia: true}
		return misled(r)
	})
	result := b.run(Options{})
	b.want(result, StatusBlocked, domain.ErrItemOwnershipUnverified)
	if errors.Is(result.Err, domain.ErrBotCheck) {
		t.Fatalf("error = %v, which pauses the site", result.Err)
	}

	// Without a failed segment the recorder's own verdict counts.
	b = newLiveBench(t)
	b.recorder.plays(misled)
	b.want(b.run(Options{}), StatusBlocked, domain.ErrBotCheck)
}

func TestLiveSegmentsAreFoundAfterTheWorkDirectoryMoved(t *testing.T) {
	b := newLiveBench(t)
	b.tries = 1
	broken := errors.New("HTTP 503 SlowDown")
	b.archive.fails["upload"] = []error{broken, broken}
	b.recorder.plays(segments("one"))
	b.want(b.run(Options{}), StatusFailed, broken)
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(b.work, moved); err != nil {
		t.Fatal(err)
	}
	b.work = moved
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantArchived(map[string]string{segmentName(1): "one"})
}
