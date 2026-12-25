package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestLiveArchiveOutageDoesNotEndTheRecording(t *testing.T) {
	broken := errors.New("HTTP 503 SlowDown")
	b := newLiveBench(t)
	b.archive.fails["append"] = slices.Repeat([]error{broken}, defaultLiveTries)
	b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
		for sequence, content := range []string{"one", "two", "three"} {
			if err := r.deliver(sequence+1, content); err != nil {
				return ports.LiveRecordResult{}, err
			}
			// The recorder goes on only when the segment has left its directory.
			if _, err := os.Stat(filepath.Join(r.request.Dir, segmentName(sequence+1))); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("segment %d is still in the recorder's directory: %v", sequence+1, err)
			}
		}
		return ports.LiveRecordResult{Ended: true}, nil
	})
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two", segmentName(3): "three"})
	if got, want := b.archive.sent, []string{segmentName(1), segmentName(2), segmentName(3)}; !slices.Equal(got, want) {
		t.Errorf("sent %v, want stream order", got)
	}
	b.wantCleaned()
}

func TestLiveRetriesAreBounded(t *testing.T) {
	broken := errors.New("HTTP 503 SlowDown")
	b := newLiveBench(t)
	b.archive.fails["append"] = slices.Repeat([]error{broken}, 2*defaultLiveTries)
	b.recorder.plays(segments("one", "two"))
	result := b.run(Options{})
	b.want(result, StatusFailed, broken)
	if !result.MadeProgress || result.ItemURL == "" {
		t.Errorf("result = %+v; want progress and the item's page", result)
	}
	// While the stream runs only until the next segment is due, in full after it.
	short := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute}
	if want := slices.Concat(short, short, slices.Repeat([]time.Duration{15 * time.Minute}, 3)); !slices.Equal(b.waits, want) {
		t.Errorf("waits = %v, want %v", b.waits, want)
	}
	if got := b.localFiles(); got[segmentName(2)] != "two" || len(got) != 1 {
		t.Errorf("local files = %v, want the segment that is not uploaded", got)
	}
	// The stream is recorded, so the next attempt only uploads.
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
}

func TestLiveArchiveTroubleDoesNotHoldUpTheRecording(t *testing.T) {
	contents := []string{"one", "two", "three", "four"}
	names := []string{segmentName(1), segmentName(2), segmentName(3), segmentName(4)}
	play := func(b *liveBench, recovers func()) {
		b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
			for index, content := range contents {
				segment := r.closed(index+1, content)
				began := b.clock
				if err := r.onSegment(r.ctx, segment); err != nil {
					return ports.LiveRecordResult{}, err
				}
				if took := b.clock.Sub(began); took > testSegment {
					t.Errorf("segment %d held up the recorder for %s", index+1, took)
				}
			}
			recovers()
			return ports.LiveRecordResult{Ended: true}, nil
		})
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantArchived(map[string]string{names[0]: "one", names[1]: "two", names[2]: "three", names[3]: "four"})
		if !slices.Equal(b.archive.sent, names) {
			t.Errorf("sent %v, want each segment once in stream order", b.archive.sent)
		}
		b.wantCleaned()
	}
	t.Run("archive is down", func(t *testing.T) {
		b := newLiveBench(t)
		b.archive.fails["present"] = slices.Repeat([]error{errors.New("HTTP 503 SlowDown")}, 1000)
		play(b, func() { b.archive.fails["present"] = nil })
	})
	// The archive takes the files but lists none of them for hours. Each
	// verification waits half an hour for that.
	t.Run("listing is slow", func(t *testing.T) {
		b := newLiveBench(t)
		b.archive.unlisted = 1000
		b.archive.onVerify = func() {
			if b.archive.unlisted > 0 {
				b.pass(30 * time.Minute)
			}
		}
		play(b, func() { b.archive.unlisted = 0 })
	})
}

func TestLiveLostUploadDoesNotKeepTheOthers(t *testing.T) {
	b := newLiveBench(t)
	b.archive.lost = segmentName(1)
	b.archive.onVerify = func() {
		if b.archive.lost != "" && len(b.archive.sent) == 1 {
			b.pass(30 * time.Minute)
		}
	}
	b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
		if err := r.deliver(1, "one"); err != nil {
			return ports.LiveRecordResult{}, err
		}
		for index, content := range []string{"two", "three"} {
			verified := b.archive.count("verify")
			if err := r.deliver(index+2, content); err != nil {
				return ports.LiveRecordResult{}, err
			}
			if got := b.archive.count("verify") - verified; got != 1 {
				t.Errorf("waited %d times for the listing of segment %d", got, index+2)
			}
			if got := b.localFiles(); len(got) != 1 || got[segmentName(1)] != "one" {
				t.Errorf("local files after segment %d = %v, want only the one that is not listed", index+2, got)
			}
		}
		b.archive.lost = ""
		return ports.LiveRecordResult{Ended: true}, nil
	})
	b.want(b.run(Options{}), StatusDone, nil)
	if want := []string{segmentName(1), segmentName(2), segmentName(3)}; !slices.Equal(b.archive.sent, want) {
		t.Errorf("sent %v, want each segment once", b.archive.sent)
	}
	b.wantCleaned()
}

// A segment that the archive accepted is not sent again by itself, however long
// it is not listed. After hours the job stops, and only the user's retry sends it.
func TestLiveAcceptedUploadIsRepeatedOnlyByHand(t *testing.T) {
	b := newLiveBench(t)
	b.tries = 1
	b.archive.unlisted = 1000
	b.recorder.plays(segments("one"))
	b.want(b.run(Options{}), StatusFailed, errNotListed)
	for range 3 {
		b.pass(liveListingTime)
		result := b.run(Options{})
		b.want(result, StatusBlocked, domain.ErrUploadUnlisted)
		if got := len(b.archive.sent); got != 1 {
			t.Fatalf("sent %d times at %s, want once", got, b.clock)
		}
	}
	b.job.Options.Resend = b.clock
	b.pass(time.Second)
	b.archive.unlisted = 0
	clear(b.archive.items[liveID]) // it never arrived
	b.want(b.run(Options{}), StatusDone, nil)
	if got := len(b.archive.sent); got != 2 {
		t.Fatalf("sent %d times after the retry, want twice", got)
	}
	b.wantCleaned()
}

func TestLiveMissingFileDoesNotKeepTheOthers(t *testing.T) {
	b := newLiveBench(t)
	b.tries = 1
	b.archive.fails["present"] = slices.Repeat([]error{errors.New("HTTP 503 SlowDown")}, 4)
	b.recorder.plays(segments("one", "two"))
	b.run(Options{})
	if err := os.Remove(filepath.Join(b.dir(), liveHeldDir, segmentName(1))); err != nil {
		t.Fatal(err)
	}
	b.archive.fails["present"] = nil
	if result := b.run(Options{}); result.Status != StatusFailed || !result.MadeProgress {
		t.Fatalf("result = %+v, want progress and the missing segment", result)
	}
	b.wantArchived(map[string]string{segmentName(2): "two"})
}
