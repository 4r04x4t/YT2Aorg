package app

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func gone() siteAnswer { return refused(domain.ErrUnavailable) }

// endedWithChat delivers segments and a chat file and ends the stream.
func endedWithChat(contents ...string) func(*recording) (ports.LiveRecordResult, error) {
	return func(r *recording) (ports.LiveRecordResult, error) {
		result, err := segments(contents...)(r)
		result.Files = r.chat(chatLine)
		return result, err
	}
}

// refusedWithChat is what a recorder does when the site stops serving the
// stream: it returns the site's error, and the chat stays in its directory.
func refusedWithChat(err error, contents ...string) func(*recording) (ports.LiveRecordResult, error) {
	return func(r *recording) (ports.LiveRecordResult, error) {
		_, deliverErr := segments(contents...)(r)
		r.chat(chatLine)
		return ports.LiveRecordResult{}, errors.Join(deliverErr, err)
	}
}

// onlyLeftovers hands over the given files of an earlier run. Then a recorder
// would ask the site, unless it was stopped.
// wantStopped fails unless the recorder is stopped before it could record.
// PLAN.md D22: what was public when it was captured is published, also when
// the creator restricts or deletes the video after the stream.
func TestLivePublishesWhatWasPublicWhenCaptured(t *testing.T) {
	for _, tc := range []struct {
		name string
		last siteAnswer
		// recorder is the error a recorder gets from the same site, nil when
		// it can still tell that the stream has ended.
		recorder error
	}{
		{name: "video deleted or private", last: gone(), recorder: domain.ErrUnavailable},
		{name: "video for members only", last: answer("subscriber_only", "was_live")},
		{name: "video still processed and unlisted", last: answer("unlisted", "post_live")},
		{name: "members only, site does not tell whether it runs", last: refused(domain.ErrMembersOnly), recorder: domain.ErrMembersOnly},
		{name: "age check, site does not tell whether it runs", last: refused(domain.ErrAgeRestricted), recorder: domain.ErrAgeRestricted},
		{name: "no answer at all", last: siteAnswer{err: errors.New("this live stream recording is not available")}},
	} {
		for _, length := range []int{1, 2} {
			contents := []string{"one", "two"}[:length]
			ends := map[string]func(*recording) (ports.LiveRecordResult, error){
				"recorder sees the end": endedWithChat(contents...),
			}
			if tc.recorder != nil {
				ends["recorder is refused"] = refusedWithChat(tc.recorder, contents...)
			}
			for end, script := range ends {
				t.Run(tc.name+"/"+end, func(t *testing.T) {
					b := newLiveBench(t)
					b.site.answers = slices.Concat(slices.Repeat([]siteAnswer{running()}, length), []siteAnswer{tc.last})
					b.recorder.plays(script)
					b.want(b.run(Options{}), StatusDone, nil)
					got := b.archive.items[liveID]
					if len(got) != length+2 || got[segmentName(1)] != "one" || got["live1.live_chat.json"] == "" {
						t.Fatalf("item = %v, want %d segments, the chat and its page", got, length)
					}
					b.wantCleaned()
				})
			}
		}
	}
}

// The video may also go away after its last segment is published.
func TestLiveChatIsArchivedWhenTheVideoGoesAwayAfterTheLastSegment(t *testing.T) {
	b := newLiveBench(t)
	b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
		result, err := refusedWithChat(domain.ErrUnavailable, "one")(r)
		b.site.then(gone())
		return result, err
	})
	b.want(b.run(Options{}), StatusDone, nil)
	if got := b.archive.items[liveID]; got[segmentName(1)] != "one" || got["live1.live_chat.json"] == "" {
		t.Fatalf("item = %v", got)
	}
	if !slices.Equal(b.waits, []time.Duration{liveGoneCheck}) || b.site.calls != 1 {
		t.Errorf("waited %v and asked %d times; want one later question before the recording is given up", b.waits, b.site.calls)
	}
	b.wantCleaned()
}

// A refusal ends a recording for good only when it lasts.
func TestLiveRefusalOfTheRecorderIsCheckedAgain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		later  siteAnswer
		status Status
		err    error
		want   map[string]string
	}{
		{name: "site serves the stream again", later: running(), status: StatusFailed, err: ErrLiveInterrupted,
			want: map[string]string{segmentName(1): "one"}},
		{name: "stream runs for members", later: answer("subscriber_only", "is_live"), status: StatusBlocked, err: domain.ErrMembersOnly},
		{name: "bot check", later: refused(domain.ErrBotCheck), status: StatusBlocked, err: domain.ErrBotCheck},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newLiveBench(t)
			b.site.answers = []siteAnswer{running(), refused(domain.ErrMembersOnly), tc.later}
			b.recorder.plays(interrupted(domain.ErrMembersOnly, "one"), segments("two"))
			b.want(b.run(Options{}), tc.status, tc.err)
			b.wantArchived(tc.want)

			b.site.then(running())
			b.want(b.run(Options{}), StatusDone, nil)
			b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
		})
	}
}

// An age check of a job that has a session is no refusal of the stream: the
// recording goes on when the user has renewed the session.
func TestLiveExpiredSessionDoesNotEndTheRecording(t *testing.T) {
	age := refused(domain.ErrAgeRestricted)
	for name, answers := range map[string][]siteAnswer{
		"while recording":             {running(), age},
		"after the last segment":      {running()},
		"after the video seemed gone": {running(), gone(), age},
	} {
		t.Run(name, func(t *testing.T) {
			b := newLiveBench(t)
			b.fetch.CookiesFile = "/session/cookies.txt"
			b.site.answers = answers
			err := domain.ErrAgeRestricted
			if name == "after the video seemed gone" {
				err = domain.ErrUnavailable
			}
			b.recorder.plays(interrupted(err, "one"), segments("two"))
			b.want(b.run(Options{}), StatusBlocked, domain.ErrAgeRestricted)
			b.site.then(age)
			b.want(b.run(Options{}), StatusBlocked, domain.ErrAgeRestricted)

			b.site.then(running())
			b.want(b.run(Options{}), StatusDone, nil)
			b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
		})
	}
}

func TestLiveStopsWhenTheRunningStreamClosesToThePublic(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answers []siteAnswer
		status  Status
		err     error
	}{
		{name: "site says it runs for members", status: StatusBlocked, err: domain.ErrMembersOnly,
			answers: []siteAnswer{answer("subscriber_only", "is_live")}},
		{name: "site does not say whether it runs", status: StatusBlocked, err: domain.ErrAccessUnverified,
			answers: []siteAnswer{answer("private", "")}},
		{name: "members only and the recording goes on", status: StatusBlocked, err: domain.ErrMembersOnly,
			answers: []siteAnswer{refused(domain.ErrMembersOnly)}},
		{name: "private and the recording goes on", status: StatusFailed, err: domain.ErrUnavailable,
			answers: []siteAnswer{gone()}},
		{name: "another video behind the link", status: StatusBlocked, err: domain.ErrAccessUnverified,
			answers: []siteAnswer{{info: domain.Info{ID: "other", Extractor: "youtube", Availability: "public"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newLiveBench(t)
			b.site.answers = append([]siteAnswer{running(), running()}, tc.answers...)
			b.recorder.plays(endedWithChat("one", "two", "three"))
			b.want(b.run(Options{}), tc.status, tc.err)
			b.wantArchived(map[string]string{segmentName(1): "one"})
			if got := b.localFiles(); got[segmentName(2)] != "two" {
				t.Fatalf("local files = %v, want the unpublished footage", got)
			}

			// Nothing changes while the stream stays closed.
			b.site.then(tc.answers[0])
			b.want(b.run(Options{}), tc.status, tc.err)
			b.wantArchived(map[string]string{segmentName(1): "one"})

			// The kept footage is published once the video is public again.
			b.site.then(answer("public", "was_live"))
			b.recorder.plays(segments())
			b.want(b.run(Options{}), StatusDone, nil)
			if got := b.archive.items[liveID]; got[segmentName(2)] != "two" {
				t.Fatalf("item = %v", got)
			}
		})
	}
}

// Segments wait in the recorder while an earlier one is uploaded. The time of
// their capture counts, not that of their delivery.
func TestLiveWaitingSegmentsAreJudgedByTheirCapture(t *testing.T) {
	for _, tc := range []struct {
		name string
		// answers follow the one at the start.
		answers []siteAnswer
		play    func(*recording) error
		status  Status
		want    map[string]string
	}{
		{name: "all captured before the refusal", status: StatusDone,
			answers: []siteAnswer{running(), gone()},
			want:    map[string]string{segmentName(1): "one", segmentName(2): "two", segmentName(3): "three"},
			play: func(r *recording) error {
				first := r.deliver(1, "one")
				two, three := r.closed(2, "two"), r.closed(3, "three")
				return errors.Join(first, r.onSegment(r.ctx, two), r.onSegment(r.ctx, three))
			}},
		{name: "the last one captured after the refusal", status: StatusFailed,
			answers: []siteAnswer{running(), gone()},
			want:    map[string]string{segmentName(1): "one"},
			play: func(r *recording) error {
				return errors.Join(r.deliver(1, "one"), r.deliver(2, "two"), r.deliver(3, "three"))
			}},
		{name: "captured before the last public answer", status: StatusFailed,
			answers: []siteAnswer{running(), gone()},
			want:    map[string]string{segmentName(1): "one", segmentName(2): "two"},
			play: func(r *recording) error {
				one, two := r.closed(1, "one"), r.closed(2, "two")
				return errors.Join(r.onSegment(r.ctx, one), r.onSegment(r.ctx, two), r.deliver(3, "three"))
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newLiveBench(t)
			b.site.answers = append([]siteAnswer{running()}, tc.answers...)
			b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
				err := tc.play(r)
				return ports.LiveRecordResult{Ended: err == nil}, err
			})
			var want error
			if tc.status == StatusFailed {
				want = domain.ErrUnavailable
			}
			b.want(b.run(Options{}), tc.status, want)
			b.wantArchived(tc.want)

			// The saved times lead to the same result in a later run.
			b.archive.sent = nil
			b.site.then(gone())
			if tc.status == StatusFailed {
				b.want(b.run(Options{}), tc.status, want)
				b.wantArchived(tc.want)
			}
		})
	}
}

func TestLiveCaptureTime(t *testing.T) {
	refusal := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name           string
		aired, written time.Duration // after the refusal
		neverRefused   bool
		want           bool
	}{
		{name: "closed before the refusal", aired: -2 * time.Minute, written: -time.Minute},
		{name: "the recorder needs a minute to close the last file", aired: -10 * time.Second, written: time.Minute},
		{name: "stream went on", aired: 30 * time.Minute, written: 31 * time.Minute, want: true},
		{name: "recording lags behind the broadcast", aired: -3 * time.Hour, written: time.Minute, want: true},
		{name: "start of the broadcast unknown", aired: 5 * time.Hour, written: -time.Minute},
		{name: "never refused", aired: time.Hour, written: time.Hour, neverRefused: true},
	} {
		state := liveState{RefusedAt: refusal}
		if tc.neverRefused {
			state.RefusedAt = time.Time{}
		}
		segment := domain.LiveSegment{EndedAt: refusal.Add(tc.aired)}
		if got := state.capturedAfterRefusal(segment, refusal.Add(tc.written)); got != tc.want {
			t.Errorf("%s: captured after the refusal = %t", tc.name, got)
		}
	}
}

// While the archive is down, segments pile up. Each of them still needs its own
// answer of the site, and one that has it needs no other.
func TestLiveArchiveOutageDoesNotHideARefusal(t *testing.T) {
	down := slices.Repeat([]error{errors.New("HTTP 503 SlowDown")}, 20)
	t.Run("stream went on without the public", func(t *testing.T) {
		b := newLiveBench(t)
		b.tries = 1
		b.archive.fails["present"] = down
		b.site.answers = []siteAnswer{running(), running(), gone()}
		b.recorder.plays(segments("one", "two", "three"))
		b.want(b.run(Options{}), StatusFailed, domain.ErrUnavailable)

		b.archive.fails["present"] = nil
		b.want(b.run(Options{}), StatusFailed, domain.ErrUnavailable)
		b.wantArchived(map[string]string{segmentName(1): "one"})
		if got := b.localFiles(); len(got) != 2 || len(b.recorder.requests) != 1 {
			t.Errorf("local files = %v after %d recordings, want the two later segments", got, len(b.recorder.requests))
		}
	})
	t.Run("stream ended", func(t *testing.T) {
		b := newLiveBench(t)
		b.tries = 1
		b.archive.fails["present"] = down[:3]
		b.site.answers = []siteAnswer{running(), running(), gone()}
		b.recorder.plays(segments("one", "two"))
		b.want(b.run(Options{}), StatusFailed, down[0])
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
	})
}

func TestLiveHeldSegmentFollowsALaterPublicAnswer(t *testing.T) {
	b := newLiveBench(t)
	b.site.answers = []siteAnswer{running(), gone(), running()}
	b.recorder.plays(segments("one", "two"))
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
}

// The recorder closes segment 2 when the server stops. The next run finds the
// stream refused, takes the file over and records nothing new.
// A bot check stops the questions at once, so that the queue pauses the site.
func TestLiveBotCheckIsNotRepeated(t *testing.T) {
	b := newLiveBench(t)
	b.tries = 2
	b.archive.fails["present"] = slices.Repeat([]error{errors.New("HTTP 503 SlowDown")}, 2)
	b.site.answers = []siteAnswer{running(), running(), refused(domain.ErrBotCheck)}
	b.recorder.plays(endedWithChat("one", "two"), segments("three"))
	b.want(b.run(Options{}), StatusBlocked, domain.ErrBotCheck)
	b.wantArchived(nil)
	// Segment 1 waits because of the archive; not even its upload is tried
	// before the queue learns about the bot check.
	if b.site.calls != 3 || b.archive.count("present") != 2 {
		t.Fatalf("asked the site %d times, archive calls %v; want no delay after the bot check", b.site.calls, b.archive.calls)
	}

	b.site.then(running())
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two", segmentName(3): "three"})
}

func TestLiveUsesTheVideoPageAfterTheFirstAnswer(t *testing.T) {
	for _, tc := range []struct{ name, link, page, want string }{
		{name: "channel link", link: "https://www.youtube.com/@x/live", page: liveURL, want: liveURL},
		{name: "page on another site", link: liveURL, page: "https://internal.example/", want: liveURL},
		{name: "no page", link: liveURL, want: liveURL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newLiveBench(t)
			b.job.URL = tc.link
			public := running()
			public.info.WebpageURL = tc.page
			b.site.answers = []siteAnswer{public}
			b.recorder.plays(segments("one"))
			b.want(b.run(Options{}), StatusDone, nil)
			if b.site.urls[0] != tc.link || b.site.urls[1] != tc.want || b.recorder.requests[0].URL != tc.want {
				t.Fatalf("probed %v, recorded %s; want %s after the first probe", b.site.urls, b.recorder.requests[0].URL, tc.want)
			}
		})
	}
}
