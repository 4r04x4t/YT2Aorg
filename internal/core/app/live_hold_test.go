package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const otherItem = "youtube-other"

// spamCheck is an archive that refuses the uploads of some files as spam. Like the real
// client, it remembers that in the job database and sends nothing to such an item again.
type spamCheck struct {
	*contentArchive
	b    *liveBench
	spam map[string]bool
}

func (a *spamCheck) put(ctx context.Context, item domain.Item, send func(context.Context, domain.Item) error) error {
	if refusal, found, err := a.b.store.Refusal(ctx, item.Identifier); found || err != nil {
		return errors.Join(fmt.Errorf("%w: it was refused before: %s", domain.ErrArchiveSpam, refusal.Message), err)
	}
	if !a.spam[item.Files[0].Name] {
		return send(ctx, item)
	}
	a.sent = append(a.sent, "refused "+item.Files[0].Name)
	a.b.refuse(item.Identifier)
	return fmt.Errorf("%w: HTTP 503", domain.ErrArchiveSpam)
}

func (a *spamCheck) Upload(ctx context.Context, item domain.Item) error {
	return a.put(ctx, item, a.contentArchive.Upload)
}

func (a *spamCheck) Append(ctx context.Context, item domain.Item) error {
	return a.put(ctx, item, a.contentArchive.Append)
}

// refuse makes the spam check hold the uploads because of an item.
func (b *liveBench) refuse(identifier string) {
	b.t.Helper()
	err := b.store.RememberRefusal(b.t.Context(), domain.Refusal{Identifier: identifier, Spam: true, Message: "appears to be spam"})
	if err != nil {
		b.t.Fatal(err)
	}
}

// lift is `yt2aorg jobs retry` with the item.
func (b *liveBench) lift(identifier string) {
	b.t.Helper()
	if err := b.store.Retry(b.t.Context(), identifier, time.Time{}); err != nil {
		b.t.Fatal(err)
	}
}

func newHoldBench(t *testing.T) *liveBench {
	b, _ := newSpamBench(t)
	return b
}

func newSpamBench(t *testing.T, spam ...string) (*liveBench, *spamCheck) {
	b := newLiveBench(t)
	archive := &spamCheck{contentArchive: b.archive, b: b, spam: map[string]bool{}}
	for _, name := range spam {
		archive.spam[name] = true
	}
	b.adjust = func(a *LiveArchiver) { a.Archive, a.Holds = archive, b.store }
	return b, archive
}

func (b *liveBench) wantUntouched() {
	b.t.Helper()
	if calls := b.archive.calls; len(calls) != 0 {
		b.t.Fatalf("archive.org was asked during the hold: %v", calls)
	}
}

func (b *liveBench) wantSent(want ...string) {
	b.t.Helper()
	if !slices.Equal(b.archive.sent, want) {
		b.t.Fatalf("sent %v\nwant %v", b.archive.sent, want)
	}
}

// A stream that begins during a hold is recorded to its end, and archive.org is not even
// asked. A restart changes nothing. After the hold everything is uploaded in order, once.
func TestAStreamIsRecordedDuringAHold(t *testing.T) {
	b := newHoldBench(t)
	b.refuse(otherItem)
	b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
		result, err := segments("one", "two", "three")(r)
		result.Files = r.chat(chatLine)
		return result, err
	})
	for range 3 { // the second and third run are those of a server that was started again
		b.want(b.run(Options{}), StatusBlocked, domain.ErrUploadsHeld)
		b.wantUntouched()
	}
	if got := b.localFiles(); len(got) != 3 || got[segmentName(1)] != "one" || got[segmentName(3)] != "three" {
		t.Fatalf("local files = %v, want the whole recording", got)
	}

	b.lift(otherItem)
	b.want(b.run(Options{}), StatusDone, nil)
	sent := b.archive.sent
	if len(sent) < 4 || !slices.Equal(sent[:3], []string{segmentName(1), segmentName(2), segmentName(3)}) ||
		len(slices.Compact(slices.Sorted(slices.Values(sent)))) != len(sent) {
		t.Fatalf("sent %v, want the segments in order, then the chat, each once", sent)
	}
	if len(b.recorder.requests) != 1 {
		t.Errorf("recorded %d times", len(b.recorder.requests))
	}
	b.wantCleaned()
}

// What only the site has is fetched when the recording ends, not when the hold does: the
// video may be deleted by then.
func TestTheDescriptionIsFetchedDuringAHold(t *testing.T) {
	b := newHoldBench(t)
	held := b.adjust
	info := livePageOf(t, "the final title", "public", "was_live")
	page := &scriptedDetails{b: b, answers: []detailsAnswer{{info: info, picture: "picture"}}}
	b.adjust = func(a *LiveArchiver) { held(a); a.Details, a.Items = page, scrubbing{} }
	b.refuse(otherItem)
	b.recorder.plays(segments("one"))
	b.want(b.run(Options{}), StatusBlocked, domain.ErrUploadsHeld)
	b.wantUntouched()

	b.site.then(gone())
	page.answers = []detailsAnswer{{err: domain.ErrUnavailable}}
	b.lift(otherItem)
	b.want(b.run(Options{}), StatusDone, nil)
	item := b.archive.items[liveID]
	if !strings.Contains(item[liveInfoFile], "the final title") || item[liveText] == "" || item[livePicture] != "picture" {
		t.Errorf("item = %v, want the files from the end of the stream", item)
	}
}

// Another upload is refused while this stream is recorded. What follows waits, and is
// uploaded by the same recording once the owner has decided.
func TestAHoldInTheMiddleOfARecording(t *testing.T) {
	b := newHoldBench(t)
	b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
		err := r.deliver(1, "one")
		b.refuse(otherItem)
		calls := len(b.archive.calls)
		err = errors.Join(err, r.deliver(2, "two"), r.deliver(3, "three"))
		if len(b.archive.calls) != calls {
			t.Errorf("archive.org was asked during the hold: %v", b.archive.calls[calls:])
		}
		b.wantSent(segmentName(1))
		b.lift(otherItem)
		return ports.LiveRecordResult{Ended: true}, errors.Join(err, r.deliver(4, "four"))
	})
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantSent(segmentName(1), segmentName(2), segmentName(3), segmentName(4))
	b.wantCleaned()
}

// The refused item is that of the stream itself. The recording goes on. At its end the
// job is blocked with the verdict, and only the owner's retry sends the rest.
func TestTheRefusedStreamIsRecordedToItsEnd(t *testing.T) {
	b, check := newSpamBench(t, segmentName(2))
	b.recorder.plays(segments("one", "two", "three"))
	b.want(b.run(Options{}), StatusBlocked, domain.ErrArchiveSpam)
	b.wantSent(segmentName(1), "refused "+segmentName(2))
	// A server that was killed before it stored the outcome does not send it either.
	b.want(b.run(Options{}), StatusBlocked, domain.ErrArchiveSpam)
	b.wantSent(segmentName(1), "refused "+segmentName(2))
	if got := b.localFiles(); got[segmentName(2)] != "two" || got[segmentName(3)] != "three" {
		t.Fatalf("local files = %v", got)
	}

	b.lift(liveID)
	b.archive.sent = nil
	clear(check.spam) // archive.org takes it now
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantSent(segmentName(2), segmentName(3))
	b.wantCleaned()
}

// The owner decides about the refused item while its stream is still recorded.
func TestTheOwnerDecidesDuringTheRecording(t *testing.T) {
	t.Run("send it again", func(t *testing.T) {
		b, check := newSpamBench(t, segmentName(1))
		b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
			err := r.deliver(1, "one")
			clear(check.spam)
			b.lift(liveID)
			return ports.LiveRecordResult{Ended: true}, errors.Join(err, r.deliver(2, "two"))
		})
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantSent("refused "+segmentName(1), segmentName(1), segmentName(2))
	})
	t.Run("go on without it", func(t *testing.T) {
		b, _ := newSpamBench(t, segmentName(1))
		b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
			err := r.deliver(1, "one")
			if err := b.store.Cancel(t.Context(), liveID); err != nil {
				t.Error(err)
			}
			return ports.LiveRecordResult{Ended: true}, errors.Join(err, r.deliver(2, "two"))
		})
		result := b.run(Options{})
		// Another spam verdict would hold the uploads again that the owner has just freed.
		b.want(result, StatusBlocked, domain.ErrArchiveRefused)
		if errors.Is(result.Err, domain.ErrArchiveSpam) || len(b.localFiles()) != 2 {
			t.Errorf("err = %v, local files = %v", result.Err, b.localFiles())
		}
		b.wantSent("refused " + segmentName(1))
	})
}

// During a hold a kept segment is all the progress there can be. Without it, a long hold
// with a few interruptions would use up the attempts, and the stream would be lost.
func TestKeptFootageCountsAsProgress(t *testing.T) {
	b := newHoldBench(t)
	b.refuse(otherItem)
	stopped := errors.New("connection reset")
	b.recorder.plays(interrupted(stopped, "one"), segments("two"))
	result := b.run(Options{})
	b.want(result, StatusFailed, stopped)
	if !result.MadeProgress {
		t.Error("no progress")
	}
	b.want(b.run(Options{}), StatusBlocked, domain.ErrUploadsHeld)
	b.wantUntouched()
	if len(b.localFiles()) != 2 {
		t.Errorf("local files = %v", b.localFiles())
	}
}

// Nobody can tell whether there is a hold. Then nothing is sent, and the recording goes on.
func TestAnUnreadableHoldSendsNothing(t *testing.T) {
	b := newLiveBench(t)
	broken := errors.New("the database is locked")
	b.adjust = func(a *LiveArchiver) { a.Holds = brokenHolds{broken} }
	b.recorder.plays(segments("one", "two"))
	b.want(b.run(Options{}), StatusFailed, broken)
	b.wantUntouched()
	if len(b.localFiles()) != 2 {
		t.Errorf("local files = %v", b.localFiles())
	}
}

type brokenHolds struct{ err error }

func (h brokenHolds) UploadHold(context.Context) (domain.UploadHold, error) {
	return domain.UploadHold{}, h.err
}

// A recording that stays on the server has nothing to do with archive.org.
func TestAKeptRecordingIgnoresTheHold(t *testing.T) {
	b, _, run := privateBench(t, domain.MembersKeepPrivate)
	b.adjust = func(a *LiveArchiver) { a.Holds = b.store }
	b.refuse(otherItem)
	b.site.then(membersStream("subscriber_only", "is_live"))
	b.recorder.plays(segments("one"))
	b.want(run(), StatusSkipped, domain.ErrKeptPrivate)
	b.wantUntouched()
}

// The limits of the disk also hold when nothing can be uploaded. The recording stops, what
// is recorded stays, and it goes on by itself when there is room again.
func TestAFullDiskDuringAHold(t *testing.T) {
	b := newHoldBench(t)
	archiver, disk := liveDisk(10_000, 1_000, 0)
	b.limit(archiver)
	b.refuse(otherItem)
	b.recorder.plays(untilStopped(func(r *recording) {
		if err := r.deliver(1, "one"); err != nil {
			t.Error(err)
		}
		disk.free.Store(999)
	}), func(r *recording) (ports.LiveRecordResult, error) {
		return ports.LiveRecordResult{Ended: true}, r.deliver(2, "two")
	})
	wantNoRoom := func(result Result) {
		t.Helper()
		if !errors.Is(result.Err, domain.ErrNeedsSpace) || !errors.Is(result.Err, domain.ErrUploadsHeld) {
			t.Fatalf("result = %+v", result)
		}
		if got := b.localFiles(); len(got) != 2 || got[segmentName(1)] != "one" {
			t.Fatalf("local files = %v, want both segments", got)
		}
		b.wantUntouched()
	}
	wantNoRoom(b.run(Options{}))
	// Without uploads, a further try would only take more of the reserve. It does not
	// even ask the site.
	asked := b.site.calls
	wantNoRoom(b.run(Options{}))
	if len(b.recorder.requests) != 1 || b.site.calls != asked {
		t.Fatalf("recorded %d times, asked the site %d times more", len(b.recorder.requests), b.site.calls-asked)
	}

	disk.free.Store(10_000)
	b.want(b.run(Options{}), StatusBlocked, domain.ErrUploadsHeld)
	b.lift(otherItem)
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantSent(segmentName(1), segmentName(2))
}

// Recordings that are over and wait on the disk count for the storage cap: nobody else
// holds their room any more.
func TestKeptRecordingsCountForTheStorageCap(t *testing.T) {
	b := newHoldBench(t)
	archiver, _ := liveDisk(10_000, 0, 1_000)
	archiver.WorkDir = b.work
	b.limit(archiver)
	b.refuse(otherItem)
	other := filepath.Join(b.work, "another-job")
	keep := func(size int64) {
		if err := errors.Join(os.MkdirAll(other, 0o700), os.WriteFile(filepath.Join(other, liveStateFile), []byte("{}"), 0o600)); err != nil {
			t.Fatal(err)
		}
		setSize(t, filepath.Join(other, "x-000001.mkv"), size)
	}
	keep(900)
	result := b.run(Options{})
	if !errors.Is(result.Err, domain.ErrNeedsSpace) || len(b.recorder.requests) != 0 {
		t.Fatalf("result = %+v, recorded %d times", result, len(b.recorder.requests))
	}
	keep(1)
	b.recorder.plays(segments("one"))
	b.want(b.run(Options{}), StatusBlocked, domain.ErrUploadsHeld)
}

// A stream that waits for the room of other recordings would be lost in silence, because
// none of them gives any back.
func TestNoStreamWaitsForRoomDuringAHold(t *testing.T) {
	b := newHoldBench(t)
	archiver, _ := liveDisk(1_250, 1_000, 0)
	b.limit(archiver)
	b.refuse(otherItem)
	claimed, err := b.disk.claim(t.Context(), t.TempDir(), domain.Info{}, testSegment, func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	defer claimed.release()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	report, err := b.runner().ArchiveMany(ctx, []string{b.job.URL}, Options{})
	if err != nil || !errors.Is(report.Results[0].Err, domain.ErrNeedsSpace) {
		t.Fatalf("report = %+v, %v", report, err)
	}
}

// A stream that waits for room when a hold begins must notice it.
func TestAHoldEndsTheWaitForRoom(t *testing.T) {
	archiver, _ := liveDisk(1_250, 1_000, 0)
	disk := archiver.LiveDisk()
	disk.interval = time.Millisecond
	first, err := disk.claim(t.Context(), t.TempDir(), domain.Info{}, testSegment, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer first.release()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	looks := 0
	_, err = disk.claim(ctx, t.TempDir(), domain.Info{}, testSegment, func() bool { looks++; return looks > 3 })
	if !errors.Is(err, domain.ErrNeedsSpace) {
		t.Errorf("err = %v after %d looks", err, looks)
	}
}

// A refusal that is not the spam check holds nothing else, so a full disk uses up attempts
// as before.
func TestARefusedStreamWithoutRoomDoesNotWaitForEver(t *testing.T) {
	b := newLiveBench(t)
	archiver, disk := liveDisk(10_000, 1_000, 0)
	b.limit(archiver)
	b.archive.fails["upload"] = []error{domain.ErrArchiveRefused}
	b.adjust = func(a *LiveArchiver) { a.Holds = b.store }
	b.recorder.plays(untilStopped(func(r *recording) {
		if err := r.deliver(1, "one"); err != nil {
			t.Error(err)
		}
		disk.free.Store(999)
	}))
	result := b.run(Options{})
	b.want(result, StatusFailed, domain.ErrNeedsSpace)
	if errors.Is(result.Err, domain.ErrUploadsHeld) {
		t.Errorf("err = %v", result.Err)
	}
}
