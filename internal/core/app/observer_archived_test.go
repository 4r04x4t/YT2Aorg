package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// indexed gives the observer an archive that can be searched and holds every
// video of the backlog that keep selects.
func (h *observerHarness) indexed(keep func(n int) bool) *indexArchive {
	archive := &indexArchive{fakeArchive: h.archive, unsure: map[string]bool{}, findErrs: map[string]error{}}
	for n, video := range h.site.videos {
		if keep(n) {
			archive.hold(video.id)
		}
	}
	h.observer.Archive = archive
	h.observer.Archived = ArchivedVideos{Archive: archive, Items: fakeItems{}}
	return archive
}

// An archived backlog costs a few searches and no request to the site, whatever
// the daily limits and the number of looks per check say.
func TestObserverSettlesAnArchivedBacklogWithoutTheSite(t *testing.T) {
	t.Parallel()
	h := newObserverHarness(t, func(channel *domain.Channel) {
		channel.Options.Backfill, channel.Options.DailyVideos = true, 3
	})
	h.older("videos", 250)
	archive := h.indexed(func(n int) bool { return n%5 != 0 })
	h.scan(0)
	if len(h.jobs.jobs) != 3 || len(h.site.probed) != 3 {
		t.Fatalf("%d jobs after %d requests, want 3 and 3", len(h.jobs.jobs), len(h.site.probed))
	}
	for _, id := range h.site.probed {
		if h.archive.existing["youtube-"+id].HasMedia {
			t.Errorf("the site was asked about the archived video %s", id)
		}
	}
	h.wantState(h.site.videos[1].id, observerUnasked)
	h.wantWaiting(47)
	if len(archive.searches) != 3 {
		t.Errorf("searches for %v videos, want three", archive.searches)
	}

	// The rest waits for the next days. Archive.org is not asked at every check.
	h.watch(20*time.Hour, 15*time.Minute)
	if len(archive.searches) > 4 {
		t.Errorf("%d searches in a day for the same waiting videos", len(archive.searches))
	}
	// Nobody looks at a settled video again.
	h.watch(48*time.Hour, 15*time.Minute)
	if h.jobsFor(h.site.videos[1].id) != 0 || h.state(h.site.videos[1].id) != observerUnasked {
		t.Errorf("the archived video was taken up again: %q", h.state(h.site.videos[1].id))
	}
}

func TestObserverGoesOnWithoutAnAnswerOfTheArchive(t *testing.T) {
	t.Parallel()
	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Backfill = true })
	h.older("videos", 5)
	archive := h.indexed(func(int) bool { return true })
	archive.searchErr = errors.New("search is down")
	report, err := h.observer.Scan(t.Context())
	if err == nil || !errors.Is(err, archive.searchErr) || report.Checked != 1 {
		t.Fatalf("report = %+v, %v", report, err)
	}
	// The look before a job finds them one by one, as before.
	if len(h.jobs.jobs) != 0 || len(h.site.probed) != 5 {
		t.Errorf("%d jobs after %d requests", len(h.jobs.jobs), len(h.site.probed))
	}
}

// Looks at videos keep the same pause as downloads, from each other and from the
// downloads of the server.
func TestObserverKeepsThePauseBetweenVideos(t *testing.T) {
	t.Parallel()
	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Backfill = true })
	h.older("videos", 6)
	h.indexed(func(n int) bool { return n < 2 })
	pauses := 0
	h.observer.Pacer = &SitePacer{}
	h.observer.Pause = func(context.Context) error { pauses++; return nil }
	h.scan(0)
	if len(h.site.probed) != 4 || pauses != 3 {
		t.Fatalf("%d looks with %d pauses, want 4 with 3", len(h.site.probed), pauses)
	}
	if err := h.observer.Pacer.wait(t.Context(), "youtube.com", h.observer.Pause); err != nil || pauses != 4 {
		t.Errorf("a download after them had no pause (%v)", err)
	}

	// Long pauses do not keep the other channels waiting: the check ends and is
	// continued soon.
	h = newObserverHarness(t, func(channel *domain.Channel) {
		channel.Options.Backfill, channel.Options.Interval = true, 24*time.Hour
	})
	h.older("videos", 20)
	h.observer.Pacer = &SitePacer{}
	h.observer.Pause = func(context.Context) error { h.now = h.now.Add(4 * time.Minute); return nil }
	began := h.now
	h.scan(0)
	if looks := len(h.site.probed); looks < 5 || looks > 9 {
		t.Errorf("%d looks in %s", looks, h.now.Sub(began))
	}
	if next := h.stored().NextCheck; next.After(began.Add(defaultChannelInterval)) {
		t.Errorf("the next check is at %s, a day later", next)
	}
	// A server that stops during a pause leaves the rest for later.
	h.now = h.now.Add(time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	h.observer.Pause = func(context.Context) error { cancel(); return ctx.Err() }
	h.site.probed = nil
	if _, err := h.observer.Scan(ctx); err != nil || len(h.site.probed) != 0 {
		t.Errorf("stop during a pause: %v, %d looks", err, len(h.site.probed))
	}
}

// A channel can be removed while archive.org is asked.
func TestObserverNoticesARemovalDuringTheSearch(t *testing.T) {
	t.Parallel()
	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Backfill = true })
	h.older("videos", 5)
	archive := h.indexed(func(int) bool { return true })
	h.observer.Archived.Archive = &hookedArchive{indexArchive: archive, hook: func() {
		if err := h.store.DeleteChannel(t.Context(), h.channel.ID); err != nil {
			t.Error(err)
		}
	}}
	if _, err := h.observer.Scan(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(h.jobs.jobs)+len(h.site.probed) != 0 {
		t.Errorf("%d jobs, %d requests after the removal", len(h.jobs.jobs), len(h.site.probed))
	}
}

// hookedArchive runs hook during a search.
type hookedArchive struct {
	*indexArchive
	hook func()
}

func (a *hookedArchive) FindMany(ctx context.Context, infos []domain.Info) ([]ports.ArchiveHit, error) {
	a.hook()
	return a.indexArchive.FindMany(ctx, infos)
}
