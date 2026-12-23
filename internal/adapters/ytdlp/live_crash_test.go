package ytdlp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// oneSidedLeftovers is the state after a round whose sound ended after 8
// seconds: the second and third segment have to be dropped.
func oneSidedLeftovers(t *testing.T) *liveSetup {
	t.Helper()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 30}}, []fakeRun{{Fragments: 30}})
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	setup.request.SegmentDuration = 40 * time.Second
	streams := liveStreams{Video: true, Audio: true, Separate: true}
	setup.writeState(liveState{
		Next: 4, Started: true, Known: true, FromStart: true, Streams: streams,
		Origin: liveBegan, CapturedAt: liveBegan, Open: 40, End: 40, Reached: 40,
		Pending: []livePart{
			{Sequence: 1, Name: "video-000001.mkv", End: 10, Last: true, liveStreams: streams},
			{Sequence: 2, Name: "video-000002.mkv", Start: 10, End: 30, Last: true, liveStreams: streams},
			{Sequence: 3, Name: "video-000003.mkv", Start: 30, End: 40, Last: true, liveStreams: streams},
		},
	})
	setup.writeSegment(1, fakeMedia("video", 10)+fakeMedia("audio", 8))
	setup.writeSegment(3, fakeMedia("video", 10))
	return setup
}

// A file that is missing counts as delivered. So a program that stops while it
// deletes segments must have noted before that they do not count.
func TestRecordSavesWhatItDropsBeforeItDeletes(t *testing.T) {
	t.Parallel()
	setup := oneSidedLeftovers(t)
	// The second segment cannot be deleted, like a file that is still open.
	stuck := filepath.Join(setup.request.Dir, "video-000002.mkv")
	if err := os.MkdirAll(filepath.Join(stuck, "content"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.record(t.Context()); err == nil {
		t.Fatal("the failed deletion was not reported")
	}
	if state := setup.state(); state.End != 8 || !state.Uneven || state.Next != 2 || len(state.Pending) > 1 {
		t.Errorf("state after the failure = %+v", state)
	}
	if err := os.RemoveAll(stuck); err != nil {
		t.Fatal(err)
	}
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(60)
	if files := setup.files(); len(files) != 0 {
		t.Errorf("files left: %q", files)
	}
}

// The queue may still hold a segment that was dropped a moment ago. Its file is
// gone, but nobody has taken it, and its number will be used again.
func TestLiveQueueForgetsADroppedSegment(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	setup.writeState(liveState{Next: 2, Delivered: 1, Started: true, Known: true, Origin: liveBegan, End: 8})
	rec, err := newLiveRecorder(setup.runner(), setup.request, setup.limits)
	if err != nil {
		t.Fatal(err)
	}
	defer rec.close()
	dropped := livePart{Sequence: 2, Name: "video-000002.mkv", Start: 8, End: 16, Last: true}
	if err := newLiveQueue(rec, setup.accept).hand(t.Context(), dropped); err != nil {
		t.Fatal(err)
	}
	if state := setup.state(); state.Delivered != 1 || len(setup.taken) != 0 {
		t.Errorf("a dropped segment counts as delivered: %+v", state)
	}
}

// The files of a segment that cannot be published are kept, so the state has
// to say first that something is missing.
func TestRecordSavesWhatItRejectsBeforeItRenames(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	setup.writeState(liveState{
		Next: 2, Started: true, Known: true, FromStart: true, Origin: liveBegan, End: 8,
		Pending: []livePart{{Sequence: 1, Name: "video-000001.mkv", End: 8, liveStreams: liveStreams{Video: true, Audio: true}}},
	})
	setup.writeSegment(1, fakeMedia("video", 8))
	rec, err := newLiveRecorder(setup.runner(), setup.request, setup.limits)
	if err != nil {
		t.Fatal(err)
	}
	defer rec.close()
	// Without the file the rename fails, like after a crash just before it.
	if err := os.Remove(filepath.Join(setup.request.Dir, "video-000001.mkv")); err != nil {
		t.Fatal(err)
	}
	if err := rec.reject(rec.ledger.snapshot().Pending[0], filepath.Join(setup.request.Dir, "video-000001.mkv")); err == nil {
		t.Error("the failed rename was not reported")
	}
	state := setup.state()
	if state.Known || len(state.Pending) != 0 || state.End != 0 {
		t.Errorf("state = %+v", state)
	}
}

// ffmpeg had just opened a file of a round that began too late, and the program
// stopped before it noticed. That file has no known place in the stream.
func TestRecordForgetsARoundThatWasNotConfirmed(t *testing.T) {
	t.Parallel()
	waiting := fakeRun{Fragments: 60, Delay: "10ms"}
	setup := newLiveSetup(t, []fakeRun{waiting}, []fakeRun{waiting})
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	setup.resumeAt(60)
	rec, err := newLiveRecorder(setup.runner(), setup.request, setup.limits)
	if err != nil {
		t.Fatal(err)
	}
	plan := livePlan{formats: separateFormats()}
	round := &liveRound{
		rec: rec, plan: plan, resume: rec.resumePoint(plan), starts: map[int]float64{},
		queue: newLiveQueue(rec, nil), gate: &liveGate{ledger: rec.ledger}, ended: make(chan sourceEnd, 2),
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // the sources end at once
	if err := round.start(ctx, rec.work); err != nil {
		t.Fatal(err)
	}
	for range round.sources {
		<-round.ended
	}
	round.ffmpeg.kill()
	for range round.ffmpeg.events { // until ffmpeg has ended
	}
	for _, input := range round.ffmpeg.inputs {
		_ = input.Close()
	}
	rec.close()
	setup.writeSegment(2, fakeMedia("video", 8)+fakeMedia("audio", 8))

	setup.site.Dir = t.TempDir() // a new log for the call after the crash
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(120)
	if second := setup.taken[1]; packetEnd(second.packets, "video") != 8 || len(setup.taken) < 5 {
		t.Errorf("segments = %+v", setup.taken)
	}
	if from := argValue(setup.recordings()[0].Args, "-ss"); from != "56" {
		t.Errorf("the recording went on at %s instead of 56", from)
	}
}

// The program stopped after ffmpeg had written its first files and before the
// recorder had noted that anything was recorded.
func TestRecordContinuesAfterAnEarlyCrash(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 20}}, []fakeRun{{Fragments: 20}})
	setup.site.Probes = []fakeProbe{{Error: timedOut}, liveProbe("post_live")}
	// The second call after the crash has to correct the time that the first
	// one could only guess.
	setup.writeState(liveState{Next: 1, Streams: liveStreams{Video: true, Audio: true, Separate: true}})
	setup.writeSegment(1, fakeMedia("video", 8)+fakeMedia("audio", 8))
	setup.writeSegment(2, fakeMedia("video", 4)+fakeMedia("audio", 4)+"video 4.0")
	if _, err := setup.record(t.Context()); err == nil {
		t.Fatal("the site did not answer, and nobody noticed")
	}
	if got := len(setup.taken); got != 2 {
		t.Fatalf("%d segments were handed over", got)
	}
	for index := range setup.taken {
		setup.taken[index].StartedAt = liveBegan.Add(time.Duration(index) * 8 * time.Second)
	}
	if result := setup.mustRecord(); !result.Ended || result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(40)
	if from := argValue(setup.recordings()[0].Args, "-ss"); from != "8" {
		t.Errorf("the recording went on at %q instead of 8", from)
	}
	if files := strings.Join(setup.files(), " "); files != "" {
		t.Errorf("files left: %s", files)
	}
}
