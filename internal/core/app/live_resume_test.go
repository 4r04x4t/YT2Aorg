package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// changingAvatars answers every request with another picture.
type changingAvatars struct{ calls int }

func (a *changingAvatars) Fetch(context.Context, string) ([]byte, string, error) {
	a.calls++
	return []byte(fmt.Sprintf("picture %d", a.calls)), "image/png", nil
}

func TestLiveEndedStreamIsNeverRecordedAgain(t *testing.T) {
	broken := errors.New("HTTP 503 SlowDown")
	for _, tc := range []struct {
		name string
		fail func(*liveBench)
	}{
		{name: "chat upload fails", fail: func(b *liveBench) { b.archive.fails["append"] = []error{nil, broken} }},
		{name: "chat verification fails", fail: func(b *liveBench) { b.archive.fails["verify"] = []error{nil, nil, broken} }},
		{name: "chat check fails", fail: func(b *liveBench) { b.archive.fails["present"] = []error{nil, nil, broken} }},
		{name: "last segment waits for the end and then fails", fail: func(b *liveBench) {
			b.site.answers = []siteAnswer{running(), running(), gone()}
			b.archive.fails["append"] = []error{broken}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newLiveBench(t)
			b.tries = 1
			b.chat = &livechat.Processor{AvatarFetcher: &changingAvatars{}}
			tc.fail(b)
			b.recorder.plays(endedWithChat("one", "two"))
			result := b.runWithChat(domain.ChatMessagesAndAvatars)
			b.want(result, StatusFailed, broken)
			if !result.MadeProgress {
				t.Error("uploaded segments are not reported as progress")
			}

			// The creator has removed the video meanwhile. An unscripted
			// recording fails the test.
			b.site.then(gone())
			b.want(b.runWithChat(domain.ChatMessagesAndAvatars), StatusDone, nil)
			if b.site.calls != 0 {
				t.Errorf("asked the site %d times about a stream that is recorded", b.site.calls)
			}
			got := b.archive.items[liveID]
			if len(got) != 5 || got[segmentName(1)] != "one" || got[segmentName(2)] != "two" {
				t.Fatalf("item = %v, want two segments, the chat, its page and the pictures", got)
			}
			b.wantCleaned()
		})
	}
}

func (b *liveBench) runWithChat(mode domain.ChatMode) Result {
	b.t.Helper()
	runner := b.runner()
	runner.Chat = mode
	report, err := runner.ArchiveMany(b.t.Context(), []string{liveURL}, Options{})
	if err != nil {
		b.t.Fatal(err)
	}
	return report.Results[0]
}

// Without its work directory only the length of the segments tells whether a
// job was finished or lost its files in the middle of the stream.
func TestLiveJobWithoutItsWorkDirectory(t *testing.T) {
	stopped := errors.New("server stopped")
	ended := func(length time.Duration) siteAnswer {
		video := answer("public", "was_live")
		video.info.Duration = length.Seconds()
		return video
	}
	for _, tc := range []struct {
		name   string
		later  siteAnswer
		record bool
	}{
		{name: "everything is archived", later: ended(testSegment + 20*time.Second)},
		{name: "the rest is missing", later: ended(2 * testSegment), record: true},
		{name: "the site does not tell the length", later: ended(0), record: true},
		{name: "the stream still runs", later: running(), record: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newLiveBench(t)
			b.recorder.plays(interrupted(stopped, "one"))
			b.want(b.run(Options{}), StatusFailed, stopped)
			if err := os.RemoveAll(b.dir()); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{segmentName(1): "one"}
			if tc.record {
				b.recorder.plays(segments("two"))
				want[segmentName(2)] = "two"
			}
			b.site.then(tc.later)
			result := b.run(Options{})
			b.want(result, StatusDone, nil)
			b.wantArchived(want)
			if result.ItemURL == "" {
				t.Errorf("result = %+v, want the item's page", result)
			}
		})
	}
}

// An archive outage must not cost footage after a restart either: recording
// goes on first, and the waiting segments follow.
func TestLiveRestartDuringAnOutageRecordsOn(t *testing.T) {
	stopped, broken := errors.New("connection reset"), errors.New("HTTP 503 SlowDown")
	b := newLiveBench(t)
	b.archive.fails["present"] = slices.Repeat([]error{broken}, 1000)
	b.recorder.plays(interrupted(stopped, "one", "two"), interrupted(stopped, "three"), func(r *recording) (ports.LiveRecordResult, error) {
		b.archive.fail("present")
		return segments("four")(r)
	})
	for _, next := range []int{1, 3} {
		b.waits = nil
		b.want(b.run(Options{}), StatusFailed, stopped)
		if got := b.recorder.requests[len(b.recorder.requests)-1].ResumeSequence; got != next {
			t.Fatalf("recording continued with number %d, want %d", got, next)
		}
	}
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two", segmentName(3): "three", segmentName(4): "four"})
	if want := []string{segmentName(1), segmentName(2), segmentName(3), segmentName(4)}; !slices.Equal(b.archive.sent, want) {
		t.Errorf("sent %v, want stream order", b.archive.sent)
	}
}

// Every minute without the recorder may be lost, so it does not wait for the
// upload of what an earlier run left.
func TestLiveBacklogIsUploadedWhileTheRecorderWorks(t *testing.T) {
	stopped, broken := errors.New("connection reset"), errors.New("HTTP 503 SlowDown")
	interruptedByAnOutage := func(t *testing.T) *liveBench {
		b := newLiveBench(t)
		b.tries = 1
		b.archive.fails["present"] = []error{broken, broken}
		b.recorder.plays(interrupted(stopped, "one"))
		b.want(b.run(Options{}), StatusFailed, stopped)
		b.wantArchived(nil)
		return b
	}
	t.Run("upload", func(t *testing.T) {
		b := interruptedByAnOutage(t)
		b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
			for deadline := time.Now().Add(30 * time.Second); b.archive.count("upload") == 0; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Error("the waiting segment is not uploaded before the next one is recorded")
					break
				}
			}
			return segments("two")(r)
		})
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
	})
	t.Run("somebody else created the item meanwhile", func(t *testing.T) {
		b := interruptedByAnOutage(t)
		b.archive.foreign = &domain.ExistingItem{Identifier: liveID, HasMedia: true}
		b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
			r.wantStopped()
			return ports.LiveRecordResult{}, r.ctx.Err()
		})
		b.want(b.run(Options{}), StatusBlocked, domain.ErrItemOwnershipUnverified)
		if b.localFiles()[segmentName(1)] != "one" {
			t.Errorf("local files = %v, want the recording", b.localFiles())
		}
	})
}

// A segment that was entered in the ledger just before a crash is still in the
// recorder's directory. The recorder must neither deliver nor replace it.
func TestLiveWaitingSegmentLeavesTheRecordersDirectory(t *testing.T) {
	stopped := errors.New("server stopped")
	for name, tc := range map[string]struct {
		later []siteAnswer
		next  string // content of segment 3
	}{
		"stream goes on":                 {later: []siteAnswer{running()}, next: "three"},
		"video is gone":                  {later: []siteAnswer{gone()}},
		"video goes away at that moment": {later: []siteAnswer{running(), gone()}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newLiveBench(t)
			b.recorder.plays(interrupted(stopped, "one"), func(r *recording) (ports.LiveRecordResult, error) {
				if left := leftoverSegments(r.request.Dir); len(left) != 0 {
					t.Errorf("recorder finds %v, which the ledger already holds", left)
				}
				if tc.next == "" {
					return ports.LiveRecordResult{}, domain.ErrUnavailable
				}
				return segments(tc.next)(r)
			})
			b.want(b.run(Options{}), StatusFailed, stopped)
			b.leaveBehind("two")
			path := filepath.Join(b.dir(), segmentName(2))
			if err := b.store.SaveLiveSegment(t.Context(), domain.LiveSegment{
				JobID: b.job.ID, Sequence: 2, Name: segmentName(2), Path: path, StartedAt: b.clock, EndedAt: b.clock,
			}); err != nil {
				t.Fatal(err)
			}
			b.site.then(tc.later...)
			b.want(b.run(Options{}), StatusDone, nil)
			want := map[string]string{segmentName(1): "one", segmentName(2): "two"}
			if tc.next != "" {
				want[segmentName(3)] = tc.next
			}
			b.wantArchived(want)
		})
	}
}

func TestLiveChatThatCannotBeRenderedIsStillArchived(t *testing.T) {
	b := newLiveBench(t)
	b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
		result, err := segments("one")(r)
		result.Files = r.chat("not JSON")
		return result, err
	})
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantArchived(map[string]string{segmentName(1): "one", "live1.live_chat.json": "not JSON"})
	if len(b.warnings) != 1 {
		t.Errorf("warnings = %v, want one", b.warnings)
	}
}

func TestLiveInterruptionIsNotDone(t *testing.T) {
	stopped := errors.New("yt-dlp exited with status 1")
	notStarted := &domain.StreamNotStartedError{StartsAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
	for _, tc := range []struct {
		name     string
		script   func(*recording) (ports.LiveRecordResult, error)
		wantErr  error
		progress bool
	}{
		{name: "recorder reports that the stream goes on", wantErr: ErrLiveInterrupted, progress: true,
			script: func(r *recording) (ports.LiveRecordResult, error) {
				return ports.LiveRecordResult{CoverageKnown: true}, r.deliver(1, "one")
			}},
		{name: "recorder fails after a segment", wantErr: stopped, progress: true, script: interrupted(stopped, "one")},
		{name: "recorder fails before a segment", wantErr: stopped, script: interrupted(stopped)},
		{name: "nothing was recorded", wantErr: errLiveEmpty, script: segments()},
		{name: "scheduled stream", wantErr: notStarted, script: interrupted(notStarted)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newLiveBench(t)
			b.recorder.plays(tc.script, segments("next"))
			result := b.run(Options{})
			b.want(result, StatusFailed, tc.wantErr)
			if result.MadeProgress != tc.progress {
				t.Errorf("progress = %t, want %t", result.MadeProgress, tc.progress)
			}
			for _, event := range b.events {
				if event.Kind == EventDone {
					t.Error("an unfinished recording was reported as done")
				}
			}
			// The next attempt records on with a new number.
			b.want(b.run(Options{}), StatusDone, nil)
			if want := map[bool]int{false: 1, true: 2}[tc.progress]; b.recorder.requests[1].ResumeSequence != want {
				t.Errorf("resumed at %d, want %d", b.recorder.requests[1].ResumeSequence, want)
			}
		})
	}

	b := newLiveBench(t)
	b.site.answers = []siteAnswer{{err: notStarted}}
	result := b.run(Options{})
	var got *domain.StreamNotStartedError
	if !errors.As(result.Err, &got) || !got.StartsAt.Equal(notStarted.StartsAt) || result.Status != StatusFailed {
		t.Fatalf("result = %+v, want the start time of the stream", result)
	}
}

func TestLiveKeepsFootageTheRecorderDidNotDeliver(t *testing.T) {
	for name, want := range map[string]struct {
		size int64
		kept bool
	}{
		segmentName(2):                    {size: 1 << 20, kept: true},
		segmentName(2) + ".incomplete-17": {size: 1 << 20, kept: true},
		segmentName(1) + ".old-17":        {size: 1 << 20},
		segmentName(2) + ".unreadable-17": {size: 900},
		"live-state.json":                 {size: 1 << 20},
	} {
		t.Run(name, func(t *testing.T) {
			b := newLiveBench(t)
			b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
				setSize(t, filepath.Join(r.request.Dir, name), want.size)
				return segments("one")(r)
			})
			b.want(b.run(Options{}), StatusDone, nil)
			if !want.kept {
				b.wantCleaned()
				return
			}
			if _, err := os.Stat(filepath.Join(b.dir(), name)); err != nil || len(b.warnings) != 1 {
				t.Fatalf("footage: %v, warnings = %v", err, b.warnings)
			}
		})
	}
}

func TestLiveDamagedStateStopsTheJob(t *testing.T) {
	for _, content := range []string{"{", "{}"} {
		b := newLiveBench(t)
		if err := os.MkdirAll(b.dir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(b.dir(), liveStateFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if result := b.run(Options{}); result.Status != StatusFailed || b.site.calls != 0 {
			t.Fatalf("state %q: result = %+v after %d probes", content, result, b.site.calls)
		}
	}
}

func TestLiveJobIDMustBeADirectoryName(t *testing.T) {
	b := newLiveBench(t)
	for _, id := range []string{"", ".", "..", "../other", "a/b", "/abs"} {
		b.job.ID = id
		if _, err := b.runner().ArchiveMany(t.Context(), []string{liveURL}, Options{}); err == nil {
			t.Errorf("job ID %q accepted", id)
		}
	}
}

func TestLiveCoverageHoldsOnlyWhatIsProved(t *testing.T) {
	early := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	late := early.Add(time.Hour)
	type proof struct {
		first, known, fromStart bool
		at                      time.Time
	}
	for _, tc := range []struct {
		name   string
		proofs []proof
		want   liveCoverage
	}{
		{name: "nothing proved", proofs: []proof{{first: true}, {}}},
		{name: "start proved", proofs: []proof{{true, true, true, early}, {true, true, true, early}},
			want: liveCoverage{true, true, early}},
		{name: "start missed", proofs: []proof{{true, true, false, late}}, want: liveCoverage{true, false, late}},
		{name: "a later run does not take the start away", proofs: []proof{{true, true, true, early}, {false, true, false, late}},
			want: liveCoverage{true, true, early}},
		{name: "a later run cannot speak for an unknown first one", proofs: []proof{{first: true}, {false, true, false, late}}},
		{name: "a later run fetches the start", proofs: []proof{{true, true, false, late}, {false, true, true, early}},
			want: liveCoverage{true, true, early}},
		{name: "a claim without proof is ignored", proofs: []proof{{true, false, true, time.Time{}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got liveCoverage
			for _, p := range tc.proofs {
				got.add(p.first, p.known, p.fromStart, p.at)
			}
			if got != tc.want {
				t.Fatalf("coverage = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestLiveCoverageOfTheFirstRunSurvivesAResume(t *testing.T) {
	first := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	stopped := errors.New("connection reset")
	b := newLiveBench(t)
	b.recorder.plays(
		func(r *recording) (ports.LiveRecordResult, error) {
			path := r.write(segmentName(1), "one")
			return ports.LiveRecordResult{}, errors.Join(r.onSegment(r.ctx, domain.LiveSegment{
				JobID: b.job.ID, Sequence: 1, Name: segmentName(1), Path: path, StartedAt: first, EndedAt: first,
				CoverageKnown: true, LiveFromStart: true, CapturedAt: first,
			}), stopped)
		},
		func(r *recording) (ports.LiveRecordResult, error) {
			return ports.LiveRecordResult{Ended: true, CoverageKnown: true, FirstCapturedAt: first.Add(time.Hour)}, r.deliver(2, "two")
		},
	)
	b.want(b.run(Options{}), StatusFailed, stopped)
	result := b.run(Options{})
	b.want(result, StatusDone, nil)
	if result.Metadata.Get("live_from_start") != "true" || result.Metadata.Get("first_captured_at") != "2026-12-10T12:00:00Z" {
		t.Errorf("metadata = %v", result.Metadata)
	}
	done := b.events[len(b.events)-1]
	if done.Kind != EventDone || !done.LiveCoverageSet || !done.LiveFromStart || !done.FirstCapturedAt.Equal(first) {
		t.Errorf("event = %+v", done)
	}
}
