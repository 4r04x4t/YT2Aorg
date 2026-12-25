package ytdlp

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// The sound of a broadcast can really end before the picture. Once the site
// has confirmed that, the rest is published as it is.
func TestRecordKeepsTheEndThatHasOneStreamOnly(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		video, audio int // fragments of 2 seconds
		length       time.Duration
	}{
		"with a segment":        {200, 30, 20 * time.Second},
		"with a short segment":  {200, 30, 10 * time.Second},
		"just before the end":   {200, 28, 20 * time.Second},
		"early in a segment":    {200, 22, 20 * time.Second},
		"within a long segment": {200, 22, time.Hour},
		"short, with a segment": {40, 30, 20 * time.Second},
		"short, before the end": {40, 28, 20 * time.Second},
		"short segments":        {40, 30, 10 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			setup := newLiveSetup(t, []fakeRun{{Fragments: tc.video}}, []fakeRun{{Fragments: tc.audio}})
			setup.request.SegmentDuration = tc.length
			most := 0
			setup.take = func(context.Context, domain.LiveSegment) error {
				files, err := liveSegmentFiles(setup.request.Dir, "video")
				most = max(most, len(files))
				return err
			}
			result := setup.mustRecord()
			if !result.Ended || result.CoverageKnown {
				t.Errorf("result = %+v", result)
			}
			picture, sound := float64(2*tc.video), float64(2*tc.audio)
			for kind, want := range map[string]float64{"video": picture, "audio": sound} {
				if end, missing := setup.reached(kind); end != want || missing != nil {
					t.Errorf("%s ends at %.0f without %v, want %.0f", kind, end, missing, want)
				}
			}
			for index, segment := range setup.taken {
				if segment.Sequence != index+1 {
					t.Errorf("segment %d has number %d", index+1, segment.Sequence)
				}
				if ends := segment.EndedAt.Sub(liveBegan).Seconds(); segment.CoverageKnown && ends > sound+liveSkew {
					t.Errorf("segment %d until %.0f claims to be complete", segment.Sequence, ends)
				}
			}
			if all := int(picture / tc.length.Seconds()); most > max(all/2, 8) {
				t.Errorf("%d of %d segment files existed at once", most, all)
			}
			if files := setup.files(); len(files) != 0 {
				t.Errorf("files left: %q", files)
			}
			// Where the sound ends, one more round has to bring nothing for it
			// before another one records the rest.
			again := slices.DeleteFunc(setup.recordings(), func(call fakeCall) bool {
				return argValue(call.Args, "-ss") != formatSeconds(sound-setup.limits.overlap.Seconds())
			})
			if len(again) != 2 {
				t.Errorf("recorded %d times from the end of the sound on, want 2", len(again))
			}
		})
	}
}

// A busy recorder may see the segments of the last round only when all of them
// are there. The first one repeats what is known, but the others are new.
func TestRecordKeepsAnEndThatArrivesAtOnce(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 30}}, []fakeRun{{Fragments: 15}})
	setup.request.SegmentDuration = 10 * time.Second
	setup.limits.overlap = 10 * time.Second
	setup.limits.poll = time.Hour // the recorder never looks during a round
	if result := setup.mustRecord(); !result.Ended || result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	for kind, want := range map[string]float64{"video": 60, "audio": 30} {
		if end, missing := setup.reached(kind); end != want || missing != nil {
			t.Errorf("%s ends at %.0f without %v, want %.0f", kind, end, missing, want)
		}
	}
	if files := setup.files(); len(files) != 0 {
		t.Errorf("files left: %q", files)
	}
}

// The longer stream was cut off, and before it could be fetched again the site
// has shortened it too.
func TestRecordReportsAnEndThatIsGone(t *testing.T) {
	t.Parallel()
	for name, video := range map[string][]fakeRun{
		"at once":           {{Fragments: 60}, {Fragments: 30}},
		"in the last round": {{Fragments: 60}, {Fragments: 60}, {Fragments: 30}},
	} {
		t.Run(name, func(t *testing.T) {
			setup := newLiveSetup(t, video, []fakeRun{{Fragments: 30}})
			setup.request.SegmentDuration = 40 * time.Second
			if result := setup.mustRecord(); !result.Ended || result.CoverageKnown {
				t.Errorf("result = %+v", result)
			}
			setup.checkTaken(60)
			if len(setup.taken) != 2 {
				t.Errorf("%d segments, want 2 without a repetition", len(setup.taken))
			}
		})
	}
}

// During a pause of the stream every round fetches the last seconds again.
// One stream is a fragment longer; that is nothing new either.
func TestRecordDoesNotRepeatAnUnevenEnd(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{quiet(12)}, []fakeRun{quiet(10)})
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe("is_live"), liveProbe("is_live"), liveProbe("post_live")}
	if result := setup.mustRecord(); !result.Ended {
		t.Errorf("result = %+v", result)
	}
	if len(setup.taken) != 3 || len(setup.recordings()) != 3 {
		t.Errorf("%d segments after %d rounds: %+v", len(setup.taken), len(setup.recordings()), setup.taken)
	}
}

// Both streams stop at different places when a recording is cancelled. What
// the shorter one lacks is new in the next round, although the segment does not
// end later than before.
func TestRecordCompletesTheShorterStream(t *testing.T) {
	t.Parallel()
	for name, ends := range map[string][2]int{"video": {20, 24}, "audio": {24, 20}} {
		t.Run(name, func(t *testing.T) {
			setup := newLiveSetup(t, []fakeRun{{Fragments: 12}}, []fakeRun{{Fragments: 12}})
			setup.site.Probes = []fakeProbe{liveProbe("post_live")}
			setup.request.SegmentDuration = time.Minute
			setup.writeSegment(1, fakeMedia("video", ends[0])+fakeMedia("audio", ends[1]))
			setup.writeState(liveState{
				Next: 2, Started: true, Known: true, FromStart: true, Origin: liveBegan, CapturedAt: liveBegan, End: 20,
				Pending: []livePart{{
					Sequence: 1, Name: "video-000001.mkv", End: 20, Last: true,
					liveStreams: liveStreams{Video: true, Audio: true, Separate: true},
				}},
			})
			if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
				t.Errorf("result = %+v", result)
			}
			setup.checkTaken(24)
			if ends := setup.taken[0].EndedAt.Sub(liveBegan); ends != 24*time.Second {
				t.Errorf("the first segment is said to end after %s", ends)
			}
		})
	}
}
