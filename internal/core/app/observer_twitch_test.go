package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// watchedSite is what the resolver answers for one Twitch channel, and archive.org.
type watchedSite struct {
	lists  map[links.TwitchSection][]ports.Entry
	videos map[string]domain.Info
	// failing holds errors by address.
	failing map[string]error
	// archived holds the identifiers that archive.org has.
	archived map[string]bool

	listed, asked, searched []string
}

func (s *watchedSite) Entries(_ context.Context, url string, _ domain.FetchOptions) ([]ports.Entry, error) {
	s.listed = append(s.listed, url)
	if err := s.failing[url]; err != nil {
		return nil, err
	}
	for _, section := range links.TwitchSections() {
		if url == links.TwitchSectionURL(watchedLogin, section) {
			return s.lists[section], nil
		}
	}
	return nil, errors.New("no such list: " + url)
}

func (s *watchedSite) Probe(_ context.Context, url string, _ domain.FetchOptions) (domain.Info, error) {
	s.asked = append(s.asked, url)
	if err := s.failing[url]; err != nil {
		return domain.Info{}, err
	}
	info, ok := s.videos[url]
	if !ok {
		return domain.Info{}, domain.ErrUnavailable
	}
	return info, nil
}

type watchedArchive struct {
	ports.Archive
	site *watchedSite
}

func (a watchedArchive) Find(_ context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	a.site.searched = append(a.site.searched, info.ID)
	if err := a.site.failing["archive.org"]; err != nil {
		return domain.ExistingItem{}, false, err
	}
	name := strings.ReplaceAll(info.Extractor, ":", "-") + "-" + info.ID
	found := a.site.archived[name] || a.site.archived["twitch-stream-"+info.StreamID]
	return domain.ExistingItem{Identifier: name, HasMedia: found}, found, nil
}

// twitchWatch watches the invented channel with the real store and a clock that
// only moves when told to.
type twitchWatch struct {
	t        *testing.T
	now      time.Time
	store    *sqlstore.Store
	site     *watchedSite
	observer *Observer
}

func newTwitchWatch(t *testing.T, options domain.ChannelOptions) *twitchWatch {
	t.Helper()
	w := &twitchWatch{t: t, now: time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC), site: &watchedSite{
		lists: map[links.TwitchSection][]ports.Entry{}, videos: map[string]domain.Info{},
		failing: map[string]error{}, archived: map[string]bool{},
	}}
	clock := func() time.Time { return w.now }
	w.store = openDispatchStore(t, clock)
	manager := ChannelManager{Channels: w.store, Now: clock}
	if _, err := manager.Add(t.Context(), ChannelAdd{URL: watchedTwitch, Collection: "x", Auto: true, UserID: 7, ChatID: 9, Options: options}); err != nil {
		t.Fatal(err)
	}
	w.observer = &Observer{Channels: w.store, Jobs: w.store, Resolver: w.site, Archive: watchedArchive{site: w.site}, Archived: ArchivedVideos{Items: fakeItems{}}, Now: clock}
	return w
}

// broadcast adds a finished past broadcast to the site.
func (w *twitchWatch) broadcast(number int, stream string, started time.Time) string {
	w.site.lists[links.TwitchBroadcasts] = append(w.site.lists[links.TwitchBroadcasts], listedBroadcast(number, stream, started))
	w.site.videos[broadcastURL(number)] = pastBroadcast(number, stream, started)
	return broadcastURL(number)
}

// check lets time pass and checks the channel. It returns the videos that Twitch
// was asked about.
func (w *twitchWatch) check(after time.Duration) []string {
	w.t.Helper()
	w.now = w.now.Add(after)
	w.site.listed, w.site.asked, w.site.searched = nil, nil, nil
	mustObserverScan(w.t, w.observer)
	return w.site.asked
}

// jobs lists every job as kind, state and address, in the order of creation.
func (w *twitchWatch) jobs() []domain.Job {
	w.t.Helper()
	jobs := mustObserverJobs(w.t, w.store)
	slices.SortFunc(jobs, func(a, b domain.Job) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return jobs
}

func (w *twitchWatch) wantJobs(want ...string) []domain.Job {
	w.t.Helper()
	jobs := w.jobs()
	got := make([]string, len(jobs))
	for i, job := range jobs {
		got[i] = string(job.Kind) + "/" + string(job.State) + " " + job.URL
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		w.t.Fatalf("jobs at %s:\n%s\nwant:\n%s", w.now.Format(time.DateTime), strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	return jobs
}

func (w *twitchWatch) wantState(id, want string) {
	w.t.Helper()
	video, err := w.store.GetObservation(w.t.Context(), "twitch-"+watchedLogin, id)
	if err != nil || video.Availability != want {
		w.t.Fatalf("state of %s at %s = %q, %v; want %q", id, w.now.Format(time.DateTime), video.Availability, err, want)
	}
}

// finish ends the only job of an address as a worker does.
func (w *twitchWatch) finish(url string, state domain.JobState, kind string) {
	w.t.Helper()
	for range w.jobs() {
		job, ok, err := w.store.Lease(w.t.Context(), "worker", time.Hour)
		if err != nil || !ok {
			break
		}
		if job.URL != url {
			defer func() {
				if err := w.store.Defer(w.t.Context(), job, job.NotBefore); err != nil {
					w.t.Error(err)
				}
			}()
			continue
		}
		job.State, job.ErrorKind = state, kind
		if err := w.store.Complete(w.t.Context(), job); err != nil {
			w.t.Fatal(err)
		}
		return
	}
	w.t.Fatalf("no job of %s is due", url)
}

func (w *twitchWatch) change(edit func(*domain.ChannelOptions)) {
	w.t.Helper()
	channel := mustObserverChannel(w.t, w.store, "twitch-"+watchedLogin)
	edit(&channel.Options)
	if err := (&ChannelManager{Channels: w.store, Now: w.observer.Now}).Update(w.t.Context(), channel); err != nil {
		w.t.Fatal(err)
	}
}

const quarter = 15 * time.Minute

func TestTwitchChannelArchivesItsPastBroadcasts(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{Delay: 6 * time.Hour})
	var urls, jobs []string
	started := map[string]time.Time{}
	for i := range 9 {
		at := w.now.Add(-time.Duration(50-5*i) * 24 * time.Hour)
		urls = append(urls, w.broadcast(1000+i, "90000"+string(rune('0'+i)), at))
		jobs, started[urls[i]] = append(jobs, "video/queued "+urls[i]), at
	}
	slices.Reverse(w.site.lists[links.TwitchBroadcasts])
	if asked := w.check(0); !slices.Equal(asked, urls) {
		t.Errorf("Twitch was asked about %v, want the oldest first", asked)
	}
	for _, job := range w.wantJobs(jobs...) {
		if want := started[job.URL].Add(6 * time.Hour); !job.NotBefore.Equal(want) {
			t.Errorf("%s is due at %s, want %s", job.URL, job.NotBefore, want)
		}
		if job.UserID != 7 || job.ChatID != 9 || job.Options.Collection != "x" {
			t.Errorf("job = %+v", job)
		}
	}
	for range 100 { // the state "public" is not looked at again, not even on the next day
		if asked := w.check(quarter); len(asked)+len(w.site.searched) != 0 || len(w.site.listed) != 1 {
			t.Fatalf("a later check asked Twitch about %v and archive.org about %v after %v", asked, w.site.searched, w.site.listed)
		}
	}
	w.wantJobs(jobs...)
	w.site.lists[links.TwitchBroadcasts] = nil // Twitch deleted them
	if asked := w.check(24 * time.Hour); len(asked) != 0 {
		t.Errorf("deleted broadcasts are asked for: %v", asked)
	}
}

// archive.org is asked first, so a video that is there costs Twitch nothing. A
// stream that was recorded directly counts as well.
func TestTwitchChannelAsksTheArchiveFirst(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{})
	w.broadcast(1, "900001", w.now.Add(-72*time.Hour))
	w.broadcast(2, "900002", w.now.Add(-48*time.Hour))
	third := w.broadcast(3, "900003", w.now.Add(-24*time.Hour))
	w.site.archived["twitch-vod-v1"], w.site.archived["twitch-stream-900002"] = true, true
	if asked := w.check(0); !slices.Equal(asked, []string{third}) || !slices.Equal(w.site.searched, []string{"v1", "v2", "v3"}) {
		t.Errorf("asked Twitch about %v and archive.org about %v", asked, w.site.searched)
	}
	w.wantJobs("video/queued " + third)
	w.wantState("v1", "public")
	w.wantState("v2", "public")
}

// When archive.org cannot answer, nothing is decided, and Twitch is left alone.
func TestTwitchChannelWaitsForTheArchive(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{})
	url := w.broadcast(1, "900001", w.now.Add(-72*time.Hour))
	w.site.failing["archive.org"] = errors.New("timeout")
	if _, err := w.observer.Scan(t.Context()); err == nil || len(w.site.asked) != 0 {
		t.Fatalf("error = %v after asking %v", err, w.site.asked)
	}
	w.wantJobs()
	delete(w.site.failing, "archive.org")
	w.check(quarter)
	w.wantJobs("video/queued " + url)
}

// A running stream that Twitch keeps gets a job that waits for its end.
func TestTwitchChannelWaitsForARunningStream(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{})
	started := w.now.Add(-3 * time.Hour)
	old := w.broadcast(1, "900001", w.now.Add(-72*time.Hour))
	w.site.lists[links.TwitchBroadcasts] = append(w.site.lists[links.TwitchBroadcasts], listedRunning(2))
	running := broadcastURL(2)
	w.site.videos[running] = runningBroadcast(2, "900002", started)
	if asked := w.check(0); !slices.Equal(asked, []string{running, old}) {
		t.Errorf("asked about %v, want the running stream first", asked)
	}
	for _, job := range w.wantJobs("video/queued "+old, "video/queued "+running) {
		if job.URL == running && !job.NotBefore.Equal(started) {
			t.Errorf("the job of the running stream is due at %s, want its start", job.NotBefore)
		}
	}
	for range 8 {
		if asked := w.check(quarter); len(asked) != 0 {
			t.Fatalf("asked again about %v", asked)
		}
	}
	w.wantJobs("video/queued "+old, "video/queued "+running)
}

// The size of a running stream is unknown, so with a daily limit in bytes its
// video gets a job after the end.
func TestTwitchChannelWithAByteLimitWaitsForTheEnd(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{DailyBytes: 10_000})
	running := broadcastURL(2)
	started := w.now.Add(-3 * time.Hour)
	w.site.lists[links.TwitchBroadcasts] = []ports.Entry{listedRunning(2)}
	w.site.videos[running] = runningBroadcast(2, "900002", started)
	if asked := w.check(0); len(asked) != 1 {
		t.Errorf("asked about %v", asked)
	}
	for range 8 {
		if asked := w.check(quarter); len(asked) != 0 {
			t.Fatalf("asked about %v although the list says that it runs", asked)
		}
	}
	w.wantJobs()
	w.site.lists[links.TwitchBroadcasts] = nil
	w.broadcast(2, "900002", started)
	w.check(quarter)
	w.wantJobs("video/queued " + running)
}

// Without a public video, the stream itself is recorded. The list says that it
// runs, so Twitch need not be asked again.
func TestTwitchChannelRecordsAStreamThatIsNotKept(t *testing.T) {
	t.Parallel()

	const stream = "316341660369"
	url := directURL(stream)
	list := []ports.Entry{listedStream(stream)}
	newWatch := func(t *testing.T, options domain.ChannelOptions) *twitchWatch {
		w := newTwitchWatch(t, options)
		w.site.lists[links.TwitchBroadcasts] = list
		w.check(0)
		return w
	}
	t.Run("recorded", func(t *testing.T) {
		t.Parallel()
		w := newWatch(t, domain.ChannelOptions{})
		job := w.wantJobs("live/queued " + url)[0]
		if len(w.site.asked) != 0 || job.NotBefore.After(w.now) {
			t.Errorf("asked %v, job due at %s", w.site.asked, job.NotBefore)
		}
		w.record(job)
		w.check(quarter)
		w.wantState(stream, "public")
		// Twitch shows a video of it after all. One copy is enough.
		w.site.lists[links.TwitchBroadcasts] = nil
		w.broadcast(5, stream, w.now.Add(-time.Hour))
		if asked := w.check(quarter); len(asked) != 0 {
			t.Errorf("asked about %v", asked)
		}
		w.wantJobs("live/done " + url)
		w.wantState("v5", "public")
	})
	t.Run("the video appears during the recording", func(t *testing.T) {
		t.Parallel()
		w := newWatch(t, domain.ChannelOptions{})
		w.site.lists[links.TwitchBroadcasts] = nil
		video := w.broadcast(5, stream, w.now.Add(-time.Hour))
		for range 4 {
			w.check(quarter)
		}
		w.wantJobs("live/queued " + url)
		w.finish(url, domain.JobFailed, "unknown")
		w.check(quarter)
		w.wantJobs("live/failed "+url, "video/queued "+video)
	})
	t.Run("a job of its video took over", func(t *testing.T) {
		t.Parallel()
		w := newWatch(t, domain.ChannelOptions{})
		mustDispatchEnqueue(t, w.store, domain.Job{URL: broadcastURL(5), UserID: 7})
		w.finish(url, domain.JobSkipped, "live_handed_over")
		w.site.lists[links.TwitchBroadcasts] = []ports.Entry{listedRunning(5)}
		if asked := w.check(quarter); len(asked) != 0 {
			t.Errorf("asked about %v", asked)
		}
		w.wantState(stream, "public")
		w.wantState("v5", "public")
		w.wantJobs("live/skipped "+url, "video/queued "+broadcastURL(5))
	})
	t.Run("it goes on after a short interruption", func(t *testing.T) {
		t.Parallel()
		w := newWatch(t, domain.ChannelOptions{})
		w.finish(url, domain.JobSkipped, "not_live")
		w.check(quarter)
		w.wantJobs("live/skipped " + url)
		w.check(quarter)
		w.wantJobs("live/queued " + url)
	})
	t.Run("over", func(t *testing.T) {
		t.Parallel()
		w := newWatch(t, domain.ChannelOptions{})
		w.finish(url, domain.JobSkipped, "not_live")
		w.site.failing[watchedTwitch] = errors.New("no answer")
		w.now = w.now.Add(quarter)
		if _, err := w.observer.Scan(t.Context()); err == nil {
			t.Fatal("the failed list was not reported")
		}
		w.wantState(stream, ports.ObservationLive) // it may still run
		delete(w.site.failing, watchedTwitch)
		w.site.lists[links.TwitchBroadcasts] = nil
		w.check(quarter)
		w.wantState(stream, ports.ObservationUnavailable)
		if asked := w.check(24 * time.Hour); len(asked) != 0 {
			t.Errorf("asked about %v", asked)
		}
	})
	t.Run("failed after a part was recorded", func(t *testing.T) {
		t.Parallel()
		w := newWatch(t, domain.ChannelOptions{})
		w.save(w.jobs()[0])
		w.finish(url, domain.JobFailed, "unknown")
		w.site.lists[links.TwitchBroadcasts] = nil
		w.check(quarter)
		w.wantJobs("live/queued " + url) // the rest waits on the disk
		w.finish(url, domain.JobFailed, "unknown")
		for range 3 {
			w.check(quarter)
		}
		w.wantJobs("live/failed " + url) // once is enough; its message tells the user
		w.wantState(stream, ports.ObservationUnavailable)
	})
	t.Run("failed, but there is a video of all", func(t *testing.T) {
		t.Parallel()
		w := newWatch(t, domain.ChannelOptions{})
		w.save(w.jobs()[0])
		w.finish(url, domain.JobFailed, "unknown")
		w.site.lists[links.TwitchBroadcasts] = nil
		video := w.broadcast(5, stream, w.now.Add(-time.Hour))
		w.check(quarter)
		w.wantJobs("live/failed "+url, "video/queued "+video)
	})
	t.Run("cancelled by the user", func(t *testing.T) {
		t.Parallel()
		w := newWatch(t, domain.ChannelOptions{})
		if err := w.store.Cancel(t.Context(), w.jobs()[0].ID); err != nil {
			t.Fatal(err)
		}
		for range 4 {
			w.check(time.Hour)
		}
		w.wantJobs("live/cancelled " + url)
	})
	t.Run("a daily limit in bytes", func(t *testing.T) {
		t.Parallel()
		w := newWatch(t, domain.ChannelOptions{DailyBytes: 1 << 40})
		w.wantJobs()
	})
	t.Run("the videos of the day are used up", func(t *testing.T) {
		t.Parallel()
		w := newTwitchWatch(t, domain.ChannelOptions{DailyVideos: 1})
		video := w.broadcast(1, "900001", w.now.Add(-time.Hour))
		w.check(0)
		w.site.lists[links.TwitchBroadcasts] = append(w.site.lists[links.TwitchBroadcasts], list...)
		w.check(quarter)
		w.wantJobs("video/queued " + video)
		w.check(12 * time.Hour) // the next day, while it still runs
		w.wantJobs("video/queued "+video, "live/queued "+url)
	})
}

// record ends a live job that archived a recording.
func (w *twitchWatch) record(job domain.Job) {
	w.t.Helper()
	w.save(job)
	w.finish(job.URL, domain.JobDone, "")
}

// save notes a part of a recording that is archived.
func (w *twitchWatch) save(job domain.Job) {
	w.t.Helper()
	segment := domain.LiveSegment{JobID: job.ID, Sequence: 1, Name: "s.mkv", Path: "/s.mkv", Size: 1,
		StartedAt: w.now.Add(-time.Minute), EndedAt: w.now}
	if err := errors.Join(w.store.SaveLiveSegment(w.t.Context(), segment),
		w.store.MarkLiveSegmentUploaded(w.t.Context(), job.ID, 1, w.now)); err != nil {
		w.t.Fatal(err)
	}
}

// Highlights, uploads and clips stay on Twitch, so their lists are read once a
// day. A section that was not selected is not read at all.
func TestTwitchChannelSections(t *testing.T) {
	t.Parallel()

	const clip = "https://clips.twitch.tv/InventedClip-1"
	w := newTwitchWatch(t, domain.ChannelOptions{Sections: []string{"clips", "highlights"}})
	w.site.lists[links.TwitchClips] = []ports.Entry{{ID: "InventedClip-1", Extractor: "twitch:clips", URL: clip}}
	w.site.videos[clip] = domain.Info{ // its page has another number and another address
		ID: "3207364882", DisplayID: "InventedClip-1", Extractor: "twitch:clips",
		WebpageURL: watchedTwitch + "/clip/InventedClip-1", LiveStatus: "not_live", Filesize: 1_000,
	}
	highlight := broadcastURL(7)
	w.site.lists[links.TwitchHighlights] = []ports.Entry{{ID: "v7", Extractor: "twitch:vod", URL: highlight}}
	w.site.videos[highlight] = pastBroadcast(7, "", w.now.Add(-300*24*time.Hour))
	w.broadcast(1, "900001", w.now.Add(-time.Hour))
	w.check(0)
	for _, job := range w.wantJobs("video/queued "+clip, "video/queued "+highlight) {
		if job.NotBefore.Before(w.now) {
			t.Errorf("%s is due at %s, before videos that Twitch deletes", job.URL, job.NotBefore)
		}
	}
	if len(w.site.listed) != 2 {
		t.Errorf("listed %v", w.site.listed)
	}
	if w.check(12 * time.Hour); len(w.site.listed) != 0 {
		t.Errorf("listed again after 12 hours: %v", w.site.listed)
	}
	if w.check(12 * time.Hour); len(w.site.listed) != 2 {
		t.Errorf("listed after a day: %v", w.site.listed)
	}
	w.finish(clip, domain.JobFailed, "unknown")
	w.check(24 * time.Hour)
	w.wantJobs("video/queued "+clip, "video/queued "+highlight)

	// A section that is no longer selected leaves its videos alone.
	w.site.lists[links.TwitchClips] = append(w.site.lists[links.TwitchClips],
		ports.Entry{ID: "InventedClip-2", Extractor: "twitch:clips", URL: "https://clips.twitch.tv/InventedClip-2"})
	w.site.failing["https://clips.twitch.tv/InventedClip-2"] = errors.New("no answer")
	w.now = w.now.Add(24 * time.Hour)
	_, _ = w.observer.Scan(t.Context())
	w.change(func(options *domain.ChannelOptions) { options.Sections = []string{"broadcasts"} })
	if asked := w.check(24 * time.Hour); !slices.Equal(asked, []string{broadcastURL(1)}) {
		t.Errorf("asked about %v", asked)
	}
}

// A list that fails does not keep the others from being read, and is read again
// after some hours.
func TestTwitchChannelSurvivesAFailingList(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{Sections: []string{"all"}})
	url := w.broadcast(1, "900001", w.now.Add(-time.Hour))
	clips := links.TwitchSectionURL(watchedLogin, links.TwitchClips)
	w.site.failing[clips] = errors.New("no answer")
	if _, err := w.observer.Scan(t.Context()); err == nil || !strings.Contains(err.Error(), "clips") {
		t.Errorf("error = %v, want one that names the clips", err)
	}
	w.wantJobs("video/queued " + url)
	delete(w.site.failing, clips)
	if w.check(5 * time.Hour); slices.Contains(w.site.listed, clips) {
		t.Error("the clips were listed again too soon")
	}
	if w.check(time.Hour); !slices.Contains(w.site.listed, clips) {
		t.Error("the clips were not listed again")
	}
}

// Nobody can fetch a deleted broadcast later. While Twitch shows it, a failed job
// is started again, but only once a day and not against the user.
func TestTwitchChannelStartsFailedJobsAgain(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		state   domain.JobState
		kind    string
		foreign bool
		// retried lists the hours after the failure at which the job is queued again,
		// when each new attempt fails at once.
		retried []int
	}{
		{name: "network", state: domain.JobFailed, kind: "unknown", retried: []int{6, 30, 54}},
		{name: "Twitch says that it is gone", state: domain.JobFailed, kind: "unavailable", retried: []int{6, 30, 54}},
		{name: "incomplete", state: domain.JobFailed, kind: "incomplete_download", retried: []int{6, 30}},
		{name: "the end was not published in time", state: domain.JobBlocked, kind: "live_not_finished", retried: []int{6, 30, 54}},
		{name: "blocked for another reason", state: domain.JobBlocked, kind: "archive_access"},
		{name: "skipped", state: domain.JobSkipped, kind: "members_only"},
		{name: "done", state: domain.JobDone},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newTwitchWatch(t, domain.ChannelOptions{})
			started := w.now.Add(-72 * time.Hour)
			url := w.broadcast(1, "900001", started)
			w.check(0)
			w.finish(url, tt.state, tt.kind)
			var retried []int
			for hour := 1; hour <= 72; hour++ {
				w.check(time.Hour)
				job := w.jobs()[0]
				if job.State != domain.JobQueued {
					continue
				}
				retried = append(retried, hour)
				if !job.NotBefore.Equal(started) {
					t.Errorf("due at %s, want the start of the broadcast", job.NotBefore)
				}
				w.finish(url, tt.state, tt.kind)
			}
			if !slices.Equal(retried, tt.retried) {
				t.Errorf("started again after %v hours, want %v", retried, tt.retried)
			}
			w.site.lists[links.TwitchBroadcasts] = nil // Twitch deleted it
			w.check(48 * time.Hour)
			w.wantJobs("video/" + string(tt.state) + " " + url)
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		w := newTwitchWatch(t, domain.ChannelOptions{})
		url := w.broadcast(1, "900001", w.now.Add(-72*time.Hour))
		w.check(0)
		if err := w.store.Cancel(t.Context(), w.jobs()[0].ID); err != nil {
			t.Fatal(err)
		}
		for range 5 {
			w.check(24 * time.Hour)
		}
		w.wantJobs("video/cancelled " + url)
	})
}

// A refusal is no final answer while the list shows the video.
func TestTwitchChannelAsksAgainForARefusedVideo(t *testing.T) {
	t.Parallel()

	for _, refusal := range []error{domain.ErrUnavailable, domain.ErrNotLive} {
		w := newTwitchWatch(t, domain.ChannelOptions{})
		url := w.broadcast(1, "900001", w.now.Add(-72*time.Hour))
		w.site.failing[url] = refusal
		w.check(0)
		w.wantState("v1", ports.ObservationUnavailable)
		if asked := w.check(5 * time.Hour); len(asked) != 0 {
			t.Errorf("asked again after 5 hours")
		}
		for range 5 { // the wait does not grow
			if asked := w.check(6 * time.Hour); len(asked) != 1 {
				t.Fatalf("not asked again after 6 hours")
			}
		}
		delete(w.site.failing, url)
		w.check(6 * time.Hour)
		w.wantJobs("video/queued " + url)
	}
}

func TestTwitchChannelLeavesRestrictedVideosAlone(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{})
	refused, told := w.broadcast(1, "900001", w.now.Add(-72*time.Hour)), w.broadcast(2, "900002", w.now.Add(-48*time.Hour))
	w.site.failing[refused] = domain.ErrMembersOnly
	info := w.site.videos[told]
	info.Availability = "subscriber_only"
	w.site.videos[told] = info
	w.check(0)
	w.wantJobs()
	w.wantState("v1", "subscriber_only")
	w.wantState("v2", "subscriber_only")
}

// The address decides which video Twitch spoke about.
func TestTwitchChannelTakesNoOtherVideo(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{})
	url := w.broadcast(1, "900001", w.now.Add(-72*time.Hour))
	w.site.videos[url] = pastBroadcast(2, "900002", w.now)
	w.check(0)
	w.wantJobs()
	w.wantState("v1", ports.ObservationUnavailable)
}

// Another person's job for the same video does the work, but may be cancelled.
func TestTwitchChannelFollowsTheJobOfAnotherUser(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{})
	url := w.broadcast(1, "900001", w.now.Add(-72*time.Hour))
	theirs := mustDispatchEnqueue(t, w.store, domain.Job{URL: url, UserID: 8})
	if asked := w.check(0); len(asked) != 0 {
		t.Errorf("asked about %v although a job exists", asked)
	}
	w.wantJobs("video/queued " + url)
	if err := w.store.Cancel(t.Context(), theirs.ID); err != nil {
		t.Fatal(err)
	}
	w.check(time.Hour)
	w.wantJobs("video/cancelled "+url, "video/queued "+url)
}

func TestTwitchChannelTellsTheNextDeletion(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{})
	manager := ChannelManager{Channels: w.store, Now: w.observer.Now}
	want := func(at time.Time) {
		t.Helper()
		states, err := manager.VideoStates(t.Context(), "twitch-"+watchedLogin)
		if err != nil || !states.NextDeletion.Equal(at) {
			t.Errorf("next deletion at %s = %s, %v; want %s", w.now, states.NextDeletion, err, at)
		}
	}
	want(time.Time{})
	oldest := w.now.Add(-50 * 24 * time.Hour)
	w.site.lists[links.TwitchBroadcasts] = []ports.Entry{listedRunning(3)}
	w.site.videos[broadcastURL(3)] = runningBroadcast(3, "900003", w.now.Add(-time.Hour))
	w.broadcast(2, "900002", w.now.Add(-24*time.Hour))
	w.broadcast(1, "900001", oldest)
	w.check(0)
	want(oldest.Add(60 * 24 * time.Hour))
	second := w.site.lists[links.TwitchBroadcasts][1]
	w.site.lists[links.TwitchBroadcasts] = []ports.Entry{second}
	w.check(quarter)
	want(second.StartedAt.Add(60 * 24 * time.Hour))
	w.site.lists[links.TwitchBroadcasts] = nil
	w.check(quarter)
	want(time.Time{})
	w.change(func(options *domain.ChannelOptions) { options.Interval = time.Hour }) // keeps what the lists told
	want(time.Time{})
}

// A bot check stops every request to the site, also for the queue.
func TestTwitchBotCheckPausesTheSite(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{})
	first := w.broadcast(1, "900001", w.now.Add(-72*time.Hour))
	w.broadcast(2, "900002", w.now.Add(-48*time.Hour))
	w.site.failing[first] = domain.ErrBotCheck
	if _, err := w.observer.Scan(t.Context()); !errors.Is(err, domain.ErrBotCheck) || len(w.site.asked) != 1 {
		t.Fatalf("error = %v after asking %v", err, w.site.asked)
	}
	if until, paused, err := w.store.PausedUntil(t.Context(), "twitch.tv"); err != nil || !paused || !until.After(w.now) {
		t.Errorf("pause = %s, %t, %v", until, paused, err)
	}
}

// More videos than one check may ask about are looked at in the next ones.
func TestTwitchBacklogIsBounded(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{})
	w.observer.MaxProbes = 4
	for i := range 10 {
		w.broadcast(1000+i, "", w.now.Add(-time.Duration(50-i)*24*time.Hour))
		w.site.archived["twitch-vod-v100"+string(rune('0'+i))] = i%2 == 0
	}
	for check, want := range []int{2, 4, 5, 5} {
		w.check(quarter * time.Duration(min(check, 1)))
		if len(w.site.searched) > 5 {
			t.Errorf("check %d asked archive.org about %d videos", check, len(w.site.searched))
		}
		if got := len(w.jobs()); got != want {
			t.Errorf("%d jobs after check %d, want %d", got, check+1, want)
		}
	}
}
