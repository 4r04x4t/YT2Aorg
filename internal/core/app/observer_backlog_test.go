package app

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func (h *observerHarness) wantWaiting(want int) {
	h.t.Helper()
	states, err := (&ChannelManager{Channels: h.store, Now: h.observer.Now}).VideoStates(h.t.Context(), h.channel.ID)
	if err != nil || states.Waiting != want {
		h.t.Fatalf("%d videos wait, want %d (%v)", states.Waiting, want, err)
	}
}

func TestObserverStopsABackfillThatIsSwitchedOff(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) {
		channel.Options.Backfill, channel.Options.Interval = true, 6*time.Hour
	})
	h.older("videos", 60)
	h.scan(0)
	h.change(func(channel *domain.Channel) { channel.Options.Backfill = false })
	h.site.videos = append(h.site.videos, observedUpload("video000001", h.now))
	if requests := h.watch(24*time.Hour, 15*time.Minute); requests > 1 {
		t.Errorf("%d requests for one new video", requests)
	}
	if len(h.jobs.jobs) != 26 || h.jobsFor("video000001") != 1 {
		t.Fatalf("%d jobs a day after the backfill was switched off with 25, %d for the new upload",
			len(h.jobs.jobs), h.jobsFor("video000001"))
	}
	if h.site.feedRequests > 6 {
		t.Errorf("%d checks in a day; the backlog still shortens the interval", h.site.feedRequests)
	}
	h.wantWaiting(0)

	listed := len(h.site.listed)
	h.change(func(channel *domain.Channel) { channel.Options.Backfill = true })
	h.wantWaiting(35)
	h.watch(24*time.Hour, 15*time.Minute)
	if len(h.jobs.jobs) != 61 || len(h.site.listed) != listed {
		t.Fatalf("resumed backfill: %d of 61 jobs, %d more listings", len(h.jobs.jobs), len(h.site.listed)-listed)
	}
}

func TestObserverStopsArchivingADeselectedSection(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Backfill = true })
	h.older("shorts", 60)
	h.scan(0)
	h.change(func(channel *domain.Channel) { channel.Options.Sections = []string{"videos"} })
	h.watch(6*time.Hour, 15*time.Minute)
	if len(h.jobs.jobs) != 25 {
		t.Fatalf("%d jobs after Shorts were deselected with 25", len(h.jobs.jobs))
	}
	h.change(func(channel *domain.Channel) { channel.Options.Sections = []string{"videos", "shorts"} })
	h.watch(6*time.Hour, 15*time.Minute)
	if len(h.jobs.jobs) != 60 {
		t.Fatalf("%d of 60 jobs after Shorts were selected again", len(h.jobs.jobs))
	}
}

// A playlist's new videos never needed a backfill, so switching it off must not
// stop them, only the older ones.
func TestObserverTellsNewVideosOfASectionFromOlderOnes(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) {
		channel.Options.Sections = []string{"playlists"}
		channel.Options.Backfill, channel.Options.DailyVideos = true, 2
	})
	h.older("playlists", 10)
	h.watch(12*time.Hour, time.Hour)
	h.older("playlists", 1)
	added := h.site.videos[10].id
	h.watch(24*time.Hour, time.Hour)
	h.wantState(added, ports.ObservationPending)
	h.change(func(channel *domain.Channel) { channel.Options.Backfill = false })
	before := len(h.jobs.jobs)
	h.watch(5*24*time.Hour, time.Hour)
	if len(h.jobs.jobs) != before+1 || h.jobsFor(added) != 1 {
		t.Fatalf("%d more jobs without a backfill, %d of them for the new video", len(h.jobs.jobs)-before, h.jobsFor(added))
	}
}

// The feed fails when the channel is listed for the first time. What it shows
// afterwards are new uploads, with or without a backfill.
func TestObserverKeepsUploadsThatAListingFoundFirst(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) {
		channel.Options.Backfill, channel.Options.DailyVideos = true, 1
	})
	h.older("videos", 5)
	upload := observedUpload("video000001", h.now)
	h.site.videos = append(h.site.videos, upload)
	h.site.sections[h.channel.URL+"/videos"] = append(h.site.sections[h.channel.URL+"/videos"], upload.id)
	h.site.failing["feed"] = errors.New("HTTP status 500")
	if report, err := h.observer.Scan(t.Context()); err == nil || report.Queued != 1 {
		t.Fatalf("scan = %+v, %v", report, err)
	}
	clear(h.site.failing)
	h.scan(time.Hour)
	h.change(func(channel *domain.Channel) { channel.Options.Backfill = false })
	h.watch(3*24*time.Hour, time.Hour)
	if len(h.jobs.jobs) != 2 || h.jobsFor(upload.id) != 1 {
		t.Fatalf("%d jobs, %d for the new upload", len(h.jobs.jobs), h.jobsFor(upload.id))
	}
}

func TestObserverArchivesAReleasedVideoWhenTheLimitAllows(t *testing.T) {
	t.Parallel()

	early := func(h *observerHarness) *siteVideo {
		return &siteVideo{id: "early000001", published: h.now, phases: []sitePhase{
			{from: h.now, err: domain.ErrMembersOnly}, {from: h.now.Add(48 * time.Hour)},
		}}
	}
	t.Run("during a backfill", func(t *testing.T) {
		t.Parallel()
		h := newObserverHarness(t, func(channel *domain.Channel) {
			channel.Options.Backfill, channel.Options.DailyVideos = true, 5
		})
		h.site.videos = append(h.site.videos, early(h))
		h.older("videos", 60)
		h.watch(5*24*time.Hour, 3*time.Hour)
		if h.jobsFor("early000001") != 1 {
			t.Fatalf("no job for the released video after %d others; state %q", len(h.jobs.jobs), h.state("early000001"))
		}
	})
	t.Run("more uploads than the limit", func(t *testing.T) {
		t.Parallel()
		h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.DailyVideos = 1 })
		h.site.videos = append(h.site.videos, early(h))
		for day := range 8 {
			for i := range 2 {
				h.site.videos = append(h.site.videos, observedUpload(fmt.Sprintf("day%02dvid%03d", day, i), h.now.AddDate(0, 0, day)))
			}
		}
		h.watch(20*24*time.Hour, 3*time.Hour)
		if len(h.jobs.jobs) != 17 || h.jobsFor("early000001") != 1 {
			t.Fatalf("%d jobs, %d for the released video; state %q",
				len(h.jobs.jobs), h.jobsFor("early000001"), h.state("early000001"))
		}
	})
	t.Run("archive.org fails at that moment", func(t *testing.T) {
		t.Parallel()
		h := newObserverHarness(t, nil)
		h.site.videos = []*siteVideo{early(h)}
		h.watch(47*time.Hour, time.Hour)
		h.archive.findErr = errors.New("archive.org does not answer")
		for h.state("early000001") == "subscriber_only" {
			h.now = h.now.Add(time.Hour)
			if _, err := h.observer.Scan(t.Context()); err != nil && !errors.Is(err, h.archive.findErr) {
				t.Fatal(err)
			}
			if h.now.After(h.channel.CreatedAt.AddDate(0, 0, 20)) {
				t.Fatal("the video is public but still recorded as members only")
			}
		}
		h.archive.findErr = nil
		h.watch(26*time.Hour, time.Hour)
		h.wantJobs("video/queued")
	})
}

// Under a byte limit a video's size is known only after a request, so the
// observer must stop asking when the rest of the day's budget is too small.
func TestObserverAsksLittleWhenTheByteLimitIsUsedUp(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) {
		channel.Options.Backfill, channel.Options.DailyBytes = true, 21_000 // ten videos
	})
	h.now = time.Date(2026, time.December, 11, 0, 0, 0, 0, time.UTC)
	h.older("videos", 100)
	for day := range 3 {
		before := len(h.jobs.jobs)
		requests := h.watch(24*time.Hour-15*time.Minute, 15*time.Minute)
		h.now = time.Date(2026, time.December, 12+day, 0, 0, 0, 0, time.UTC)
		if queued := len(h.jobs.jobs) - before; queued != 10 || requests > 15 {
			t.Errorf("day %d: %d requests for %d jobs", day+1, requests, queued)
		}
	}
	h.wantWaiting(70)
}

// The settings change while the site is asked about one of the older videos. It
// must resume with the others.
func TestObserverKeepsTheBackfillVideoItWasAskingAbout(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Backfill = true })
	h.older("videos", 3)
	h.site.during = func(string) {
		h.site.during = nil
		h.change(func(channel *domain.Channel) { channel.Options.Backfill = false })
	}
	h.watch(time.Hour, 15*time.Minute)
	h.wantJobs("")
	h.change(func(channel *domain.Channel) { channel.Options.Backfill = true })
	h.watch(time.Hour, 15*time.Minute)
	h.wantJobs("video/queued video/queued video/queued")
}

// A stream from the listing of the Live tab stops counting as open when the tab
// is deselected, and is picked up again afterwards.
func TestObserverSetsAsideAStreamOfADeselectedSection(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Backfill = true })
	h.older("streams", 1)
	stream := h.site.videos[0]
	stream.phases = []sitePhase{{live: "is_live"}, {from: h.now.Add(6 * time.Hour), live: "was_live"}}
	wantStreams := func(want int) {
		t.Helper()
		states, err := (&ChannelManager{Channels: h.store}).VideoStates(t.Context(), h.channel.ID)
		if err != nil || states.Streams != want {
			t.Fatalf("%d open streams, want %d (%v)", states.Streams, want, err)
		}
	}
	h.scan(0)
	h.wantJobs("live/queued")
	h.jobs.jobs[0].State = domain.JobFailed
	wantStreams(1)
	h.change(func(channel *domain.Channel) { channel.Options.Sections = []string{"videos"} })
	h.watch(12*time.Hour, time.Hour)
	h.wantJobs("live/failed")
	wantStreams(0)
	h.change(func(channel *domain.Channel) { channel.Options.Sections = []string{"streams"} })
	h.watch(time.Hour, 15*time.Minute)
	h.wantJobs("live/failed video/queued")
}

// Four small uploads early each day leave no room for a large one that comes
// later. It is tried first on the next day, when the whole limit is free.
func TestObserverGivesALargeVideoTheNextDay(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.DailyBytes = 10_000 })
	h.now = time.Date(2026, time.December, 11, 0, 0, 0, 0, time.UTC)
	for day := range 6 {
		for i := range 4 {
			h.site.videos = append(h.site.videos, observedUpload(fmt.Sprintf("day%dvid%04d", day, i),
				h.now.Add(time.Duration(24*day+i+1)*time.Hour)))
		}
		if day == 0 {
			large := observedUpload("large000001", h.now.Add(5*time.Hour))
			large.size = 4_500
			h.site.videos = append(h.site.videos, large)
		}
	}
	h.watch(25*time.Hour, 15*time.Minute)
	if h.jobsFor("large000001") != 1 {
		t.Fatalf("the large video still waits on the next day after %d jobs", len(h.jobs.jobs))
	}
	h.watch(9*24*time.Hour, 3*time.Hour)
	if len(h.jobs.jobs) != 25 {
		t.Fatalf("%d of 25 jobs", len(h.jobs.jobs))
	}
}

// No day is long enough for these videos. They must neither use up the others'
// budget nor be asked about every day, and they stay known.
func TestObserverSetsAsideVideosAboveTheByteLimit(t *testing.T) {
	t.Parallel()

	for name, size := range map[string]int64{"larger than a day's limit": 6_000, "without an estimate": -1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newObserverHarness(t, func(channel *domain.Channel) {
				channel.Options.Backfill, channel.Options.DailyBytes = true, 10_000
			})
			h.older("videos", 20)
			for _, video := range h.site.videos[:10] {
				video.size = size
			}
			requests, problems := 0, 0
			for range 40 * 4 {
				h.now, h.site.probed = h.now.Add(6*time.Hour), nil
				if _, err := h.observer.Scan(t.Context()); err != nil {
					if !strings.Contains(err.Error(), "daily byte limit") {
						t.Fatal(err)
					}
					problems++
				}
				requests += len(h.site.probed)
			}
			if len(h.jobs.jobs) != 10 || problems == 0 {
				t.Fatalf("%d of 10 jobs, %d reports about the others", len(h.jobs.jobs), problems)
			}
			if requests > 10+10*20 {
				t.Errorf("%d requests in 40 days for ten videos that cannot be archived", requests)
			}
			h.wantWaiting(10)
			want := 20 // without a limit, or one for the first day of a higher one
			h.change(func(channel *domain.Channel) {
				if channel.Options.DailyBytes = 0; size > 0 {
					channel.Options.DailyBytes, want = 2*size, 11
				}
			})
			h.watch(time.Hour, 15*time.Minute)
			if len(h.jobs.jobs) != want {
				t.Fatalf("%d jobs an hour after the limit was raised, want %d", len(h.jobs.jobs), want)
			}
		})
	}
}

// What another user decides about their own job says nothing about the channel.
func TestObserverIgnoresDecisionsOfOtherUsers(t *testing.T) {
	t.Parallel()

	const owner, other = 5, 777
	for _, state := range []domain.JobState{domain.JobCancelled, domain.JobFailed, domain.JobDone} {
		for _, user := range []int64{owner, other} {
			t.Run(fmt.Sprintf("%s by %d", state, user), func(t *testing.T) {
				t.Parallel()
				h := newObserverHarness(t, func(channel *domain.Channel) {
					channel.UserID, channel.Options.DailyVideos = owner, 1
				})
				h.site.videos = []*siteVideo{observedUpload("video000001", h.now), observedUpload("video000002", h.now)}
				h.scan(0)
				waiting := "video000001"
				if h.jobsFor(waiting) == 1 {
					waiting = "video000002"
				}
				h.now = h.now.Add(time.Hour)
				job, err := h.jobs.Enqueue(t.Context(), domain.Job{URL: observedURL(waiting), Kind: domain.JobVideo, UserID: user})
				if err != nil {
					t.Fatal(err)
				}
				h.jobs.find(job.ID).State = state
				h.watch(48*time.Hour, time.Hour)
				ignored := user == other && state != domain.JobDone
				if got := len(h.jobs.jobs) - 2; ignored && got != 1 || !ignored && got != 0 {
					t.Fatalf("jobs = %s", h.summary())
				}
				h.wantState(waiting, "public")
			})
		}
	}
}

// The channel uses an unfinished job of somebody else. When that user cancels
// it, the video or stream is still missing.
func TestObserverReplacesACancelledSharedJob(t *testing.T) {
	t.Parallel()

	for name, video := range map[string]func(time.Time) *siteVideo{
		"video": func(now time.Time) *siteVideo { return observedUpload("video000001", now) },
		"stream": func(now time.Time) *siteVideo {
			stream := observedStream(now, now)
			stream.phases = stream.phases[:2]
			return stream
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newObserverHarness(t, nil)
			h.site.videos = []*siteVideo{video(h.now)}
			job, err := h.jobs.Enqueue(t.Context(), domain.Job{
				URL: observedURL(h.site.videos[0].id), Kind: domain.JobVideo, UserID: 777,
			})
			if err != nil {
				t.Fatal(err)
			}
			h.scan(time.Minute)
			if len(h.jobs.jobs) != 1 {
				t.Fatalf("the job was doubled: %s", h.summary())
			}
			h.jobs.find(job.ID).State = domain.JobCancelled
			h.watch(26*time.Hour, time.Hour)
			if h.jobsFor(h.site.videos[0].id) != 1 {
				t.Fatalf("jobs = %s, state %q", h.summary(), h.state(h.site.videos[0].id))
			}
		})
	}
}

// A stream is removed after its live job was blocked. Nobody works on it, so it
// is a video that is gone like any other.
func TestObserverRecordsARemovedStreamWithABlockedJob(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		err  error
		want string
	}{
		"removed": {domain.ErrUnavailable, ports.ObservationUnavailable}, "members only": {domain.ErrMembersOnly, "subscriber_only"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newObserverHarness(t, nil)
			back := h.now.AddDate(0, 0, 14)
			h.site.videos = []*siteVideo{{id: observedStreamID, published: h.now, phases: []sitePhase{
				{from: h.now, live: "is_live"}, {from: h.now.Add(2 * time.Hour), err: tt.err}, {from: back, live: "was_live"},
			}}}
			h.scan(0)
			h.jobs.jobs[0].State = domain.JobBlocked
			h.jobs.jobs[0].UpdatedAt = h.now
			h.watch(4*time.Hour, 15*time.Minute)
			h.wantState(observedStreamID, tt.want)
			if requests := h.watch(9*24*time.Hour, 2*time.Hour); requests > 10 {
				t.Errorf("%d requests in nine days for a stream that is gone", requests)
			}
			h.watch(20*24*time.Hour, 12*time.Hour)
			h.wantJobs("video/queued") // it came back
		})
	}
}
