package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func onlyLeftovers(err error, repaired bool, sequences ...int) func(*recording) (ports.LiveRecordResult, error) {
	return func(r *recording) (ports.LiveRecordResult, error) {
		for _, sequence := range sequences {
			if err := r.handOver(sequence, repaired); err != nil {
				return ports.LiveRecordResult{}, err
			}
		}
		if len(sequences) > 0 && r.ctx.Err() == nil {
			r.t.Error("the recorder may go on after it has handed over the last file")
		}
		r.wantStopped()
		return ports.LiveRecordResult{}, err
	}
}

func (r *recording) wantStopped() {
	r.t.Helper()
	select {
	case <-r.ctx.Done():
	case <-time.After(30 * time.Second):
		r.t.Error("the recorder was not stopped although the stream is refused")
	}
}

func TestLiveInterruptedRecordingIsPublishedAfterTheVideoIsGone(t *testing.T) {
	stopped := errors.New("connection reset")
	for _, tc := range []struct {
		name  string
		later siteAnswer
		err   error
	}{
		{name: "deleted", later: gone(), err: domain.ErrUnavailable},
		{name: "members only", later: refused(domain.ErrMembersOnly), err: domain.ErrMembersOnly},
		{name: "unlisted", later: answer("unlisted", "was_live"), err: domain.ErrAccessUnverified},
	} {
		for _, repaired := range []bool{false, true} {
			t.Run(tc.name, func(t *testing.T) {
				b := newLiveBench(t)
				b.fetch.CookiesFile = "/session/cookies.txt"
				b.recorder.plays(interrupted(stopped, "one"), onlyLeftovers(tc.err, repaired, 2))
				b.want(b.run(Options{}), StatusFailed, stopped)
				b.leaveBehind("two")

				b.site.then(tc.later)
				b.want(b.run(Options{}), StatusDone, nil)
				b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
				if got := b.recorder.requests[1].Fetch.CookiesFile; got != "" {
					t.Errorf("recorder got the session %q for a stream that is not public", got)
				}
				b.wantCleaned()
			})
		}
	}
}

func TestLiveRunOfARefusedStream(t *testing.T) {
	stopped := errors.New("connection reset")
	t.Run("recorded on after the refusal", func(t *testing.T) {
		b := newLiveBench(t)
		b.site.answers = []siteAnswer{running(), gone()}
		b.recorder.plays(interrupted(stopped, "one"), onlyLeftovers(domain.ErrUnavailable, true, 2))
		b.want(b.run(Options{}), StatusFailed, stopped)
		b.leaveBehind("two")
		for range 2 {
			b.want(b.run(Options{}), StatusFailed, domain.ErrUnavailable)
			b.wantArchived(nil)
		}
		if len(b.localFiles()) != 2 {
			t.Errorf("local files = %v, want both segments", b.localFiles())
		}
	})
	t.Run("the file cannot be read", func(t *testing.T) {
		b := newLiveBench(t)
		b.recorder.plays(interrupted(stopped, "one"), func(r *recording) (ports.LiveRecordResult, error) {
			path := filepath.Join(r.request.Dir, segmentName(2))
			if err := os.Rename(path, path+".unreadable-1"); err != nil {
				t.Error(err)
			}
			return onlyLeftovers(context.Canceled, false)(r)
		})
		b.want(b.run(Options{}), StatusFailed, stopped)
		b.leaveBehind("header only")
		b.site.then(answer("unlisted", "was_live"))
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantArchived(map[string]string{segmentName(1): "one"})
	})
	t.Run("the recorder could not hand the file over", func(t *testing.T) {
		b := newLiveBench(t)
		b.recorder.plays(interrupted(stopped, "one"), func(*recording) (ports.LiveRecordResult, error) {
			return ports.LiveRecordResult{}, errors.Join(domain.ErrUnavailable, errors.New("ffmpeg did not start"))
		}, onlyLeftovers(domain.ErrUnavailable, false, 2))
		b.want(b.run(Options{}), StatusFailed, stopped)
		b.leaveBehind("two")
		b.site.then(gone())
		b.want(b.run(Options{}), StatusFailed, domain.ErrUnavailable)
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
	})
	t.Run("the site answers the recorder with a bot check", func(t *testing.T) {
		b := newLiveBench(t)
		b.recorder.plays(interrupted(stopped, "one"), func(*recording) (ports.LiveRecordResult, error) {
			return ports.LiveRecordResult{}, domain.ErrBotCheck
		}, onlyLeftovers(domain.ErrUnavailable, false, 2))
		b.want(b.run(Options{}), StatusFailed, stopped)
		b.leaveBehind("two")
		b.site.then(gone())
		b.want(b.run(Options{}), StatusBlocked, domain.ErrBotCheck)
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
	})
}

func TestLiveNeverPublishesNewFootageOfAClosedVideo(t *testing.T) {
	stopped := errors.New("connection reset")
	t.Run("recorder still captures something", func(t *testing.T) {
		b := newLiveBench(t)
		b.recorder.plays(interrupted(stopped, "one"), func(r *recording) (ports.LiveRecordResult, error) {
			r.ctx = context.WithoutCancel(r.ctx)
			return segments("two")(r)
		})
		b.want(b.run(Options{}), StatusFailed, stopped)
		b.site.then(gone())
		for range 2 {
			b.want(b.run(Options{}), StatusFailed, domain.ErrUnavailable)
			b.wantArchived(map[string]string{segmentName(1): "one"})
		}
	})
	t.Run("unlisted video is not recorded", func(t *testing.T) {
		b := newLiveBench(t)
		b.recorder.plays(interrupted(stopped, "one"), onlyLeftovers(context.Canceled, false))
		b.want(b.run(Options{}), StatusFailed, stopped)
		b.site.then(answer("unlisted", "was_live"))
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantArchived(map[string]string{segmentName(1): "one"})
	})
	t.Run("no proof from an earlier run", func(t *testing.T) {
		b := newLiveBench(t)
		b.site.then(gone())
		b.want(b.run(Options{}), StatusFailed, domain.ErrUnavailable)
		if len(b.recorder.requests) != 0 || b.archive.count("upload") != 0 {
			t.Error("a video that never was public reached the recorder or the archive")
		}
	})
	// A file that the recorder drops does not make new footage under the same
	// number older than it is.
	t.Run("stream closes after a restart", func(t *testing.T) {
		b := newLiveBench(t)
		b.recorder.plays(interrupted(stopped, "one"), func(r *recording) (ports.LiveRecordResult, error) {
			path := filepath.Join(r.request.Dir, segmentName(2))
			if err := os.Rename(path, path+".unreadable-1"); err != nil {
				t.Error(err)
			}
			err := errors.Join(r.deliver(2, "members"), r.deliver(3, "members too"))
			return ports.LiveRecordResult{Ended: err == nil}, err
		})
		b.want(b.run(Options{}), StatusFailed, stopped)
		b.leaveBehind("header only")
		b.site.then(running(), gone())
		b.want(b.run(Options{}), StatusFailed, domain.ErrUnavailable)
		b.wantArchived(map[string]string{segmentName(1): "one"})
	})
}
