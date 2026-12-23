package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// A channel that is checked once a day has ten uploads a day, and the feed shows
// 15. A check that was cut off must be repeated before the next day.
func TestObserverRepeatsAnInterruptedCheck(t *testing.T) {
	t.Parallel()

	crash := errors.New("the server crashed")
	for name, interrupt := range map[string]func(h *observerHarness, stop func()){
		"stop during the feed": func(h *observerHarness, stop func()) { h.site.listing = stop },
		"stop during a listing": func(h *observerHarness, stop func()) {
			h.site.listing = func() {
				if len(h.site.listed) > 0 {
					stop()
				}
			}
		},
		"stop during a video": func(h *observerHarness, stop func()) { h.site.during = func(string) { stop() } },
		"crash during the feed": func(h *observerHarness, _ func()) {
			h.site.listing = func() { panic(crash) }
		},
		"pause during the feed": func(h *observerHarness, _ func()) {
			h.site.listing = func() {
				if err := h.store.SetChannelPaused(t.Context(), h.channel.ID, true); err != nil {
					t.Error(err)
				}
			}
		},
		"bot check":   func(h *observerHarness, _ func()) { h.site.failing["feed"] = domain.ErrBotCheck },
		"feed outage": func(h *observerHarness, _ func()) { h.site.failing["feed"] = errors.New("HTTP status 500") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newObserverHarness(t, func(channel *domain.Channel) {
				channel.Options.Backfill = true
				channel.Options.Interval, channel.Options.Cron = 0, "0 12 * * *"
			})
			upload := func(day int) {
				for i := range 10 {
					h.site.videos = append(h.site.videos,
						observedUpload(fmt.Sprintf("day%dvid%04d", day, i), h.now.Add(time.Duration(i-10)*time.Minute)))
				}
			}
			upload(1)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			interrupt(h, stop)
			func() {
				defer func() {
					if cause := recover(); cause != nil && cause != any(crash) {
						panic(cause)
					}
				}()
				_, _ = h.observer.Scan(ctx)
			}()
			h.site.listing, h.site.during = nil, nil
			clear(h.site.failing)
			if err := h.store.SetChannelPaused(t.Context(), h.channel.ID, false); err != nil {
				t.Fatal(err)
			}
			if ctx.Err() != nil {
				h.scan(time.Second) // the server is back, and the check is still due
			}
			h.watch(61*time.Minute, time.Minute)
			if len(h.jobs.jobs) != 10 {
				t.Fatalf("%d of 10 uploads have a job an hour later; next check %s", len(h.jobs.jobs), h.stored().NextCheck)
			}
			checks, err := h.store.ListChannelBackfillChecks(t.Context(), h.channel.ID)
			if err != nil || len(checks) != 3 {
				t.Fatalf("listed sections = %v, %v", checks, err)
			}
			// From then on the channel keeps its own schedule.
			if next := h.stored().NextCheck; next.Hour() != 12 || next.Sub(h.now) < 22*time.Hour {
				t.Fatalf("next check %s", next)
			}
		})
	}
}

// A listing may take minutes. What a command says meanwhile counts for all it
// brings.
func TestObserverAppliesNewSettingsToARunningListing(t *testing.T) {
	t.Parallel()

	for name, act := range map[string]func(*observerHarness) error{
		"backfill switched off": func(h *observerHarness) error {
			h.change(func(channel *domain.Channel) { channel.Options.Backfill = false })
			return nil
		},
		"section deselected": func(h *observerHarness) error {
			h.change(func(channel *domain.Channel) { channel.Options.Sections = []string{"shorts"} })
			return nil
		},
		"removed and added again": func(h *observerHarness) error { return registerAgain(t.Context(), h, true) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Backfill = true })
			h.older("videos", 30)
			h.site.listing = func() {
				if len(h.site.listed) > 0 {
					h.site.listing = nil
					if err := act(h); err != nil {
						t.Error(err)
					}
				}
			}
			h.watch(12*time.Hour, time.Hour)
			h.wantJobs("")
			h.wantWaiting(0)
			// The listing was not lost either: a backfill starts from the beginning.
			h.change(func(channel *domain.Channel) {
				channel.Options.Backfill, channel.Options.Sections = true, []string{"videos"}
			})
			h.watch(2*time.Hour, 15*time.Minute)
			if len(h.jobs.jobs) != 30 {
				t.Fatalf("%d of 30 jobs after the backfill was asked for again", len(h.jobs.jobs))
			}
		})
	}
}

// registerAgain removes the channel and adds it without a backfill.
func registerAgain(ctx context.Context, h *observerHarness, auto bool) error {
	h.now = h.now.Add(time.Second)
	manager := &ChannelManager{Channels: h.store, Now: h.observer.Now}
	if err := manager.Remove(ctx, h.channel.ID); err != nil {
		return err
	}
	_, err := manager.Add(ctx, ChannelAdd{URL: h.channel.URL, Collection: "second", Auto: auto})
	return err
}

func TestObserverIgnoresAnOldFeedAfterANewRegistration(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, nil)
	h.site.videos = []*siteVideo{observedUpload("video000001", h.now)}
	h.site.listing = func() {
		h.site.listing = nil
		h.now = h.now.Add(time.Second)
		if err := registerAgain(t.Context(), h, false); err != nil {
			t.Error(err)
		}
	}
	mustObserverScan(t, h.observer)
	h.wantWaiting(0)
	if stored := h.stored(); stored.FeedETag != "" || stored.Collection != "second" {
		t.Fatalf("the new registration = %+v", stored)
	}
}

// The selection changes while the site or archive.org is asked about a video.
func TestObserverAppliesNewSettingsAfterALookup(t *testing.T) {
	t.Parallel()

	for _, during := range []string{"the site", "archive.org"} {
		t.Run(during, func(t *testing.T) {
			t.Parallel()
			h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Sections = []string{"videos"} })
			h.site.videos = []*siteVideo{observedUpload("video000001", h.now)}
			deselect := func() {
				h.change(func(channel *domain.Channel) { channel.Options.Sections = []string{"streams"} })
			}
			if during == "the site" {
				h.site.during = func(string) { deselect() }
			} else {
				h.observer.Archive = &slowArchive{fakeArchive: h.archive, during: deselect}
			}
			h.scan(0)
			h.wantJobs("")
			h.site.during, h.observer.Archive = nil, h.archive
			h.scan(15 * time.Minute)
			h.wantJobs("")
			h.wantState("video000001", "unselected")
		})
	}
}

// A section is selected while the feed is read or a video of it is looked up.
// The feed does not repeat the video, so it must not be dismissed.
func TestObserverAppliesANewSelectionToWhatItIsReading(t *testing.T) {
	t.Parallel()

	for _, during := range []string{"feed", "video"} {
		t.Run(during, func(t *testing.T) {
			t.Parallel()
			h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Sections = []string{"videos"} })
			video := observedUpload("video000001", h.now)
			h.site.videos = []*siteVideo{video}
			choose := func() {
				h.change(func(channel *domain.Channel) { channel.Options.Sections = []string{"shorts", "streams"} })
			}
			if during == "feed" {
				video.short = true
				h.site.listing = choose
			} else {
				video.phases[0].live = "was_live"
				h.site.during = func(string) { choose() }
			}
			h.scan(0)
			h.wantJobs("video/queued")
		})
	}
}

type slowArchive struct {
	*fakeArchive
	during func()
}

func (a *slowArchive) Find(ctx context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	a.during()
	return a.fakeArchive.Find(ctx, info)
}
