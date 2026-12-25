package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// The list of past broadcasts becomes one job per broadcast. Twitch deletes the
// oldest first, so it runs first, also before videos that waited already.
func TestPastBroadcastsAreQueuedOldestFirst(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	waiting := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
	clock.advance(time.Minute)
	resolver := &fakeResolver{entries: map[string][]ports.Entry{}}
	var want []string
	for i := range 9 {
		started := clock.now().Add(-time.Duration(50-5*i) * 24 * time.Hour)
		resolver.entries[watchedArchives] = append(resolver.entries[watchedArchives], listedBroadcast(1000+i, "900", started))
		want = append(want, broadcastURL(1000+i))
	}
	slices.Reverse(resolver.entries[watchedArchives]) // the order of the list must not matter
	jobs, err := (JobSubmitter{Store: store, Resolver: resolver}).Submit(
		t.Context(), []string{watchedArchives}, Options{Collection: "x"}, 0, 0)
	if err != nil || len(jobs) != 9 {
		t.Fatalf("jobs = %+v, %v; want nine", jobs, err)
	}
	if len(resolver.probed) != 0 {
		t.Errorf("the list cost %d more requests", len(resolver.probed))
	}
	for i, url := range append(want, waiting.URL) {
		job, ok, err := store.Lease(t.Context(), "worker", time.Hour)
		if err != nil || !ok || job.URL != url || job.Kind != domain.JobVideo {
			t.Fatalf("job %d = %s (%s), %t, %v; want %s", i+1, job.URL, job.Kind, ok, err, url)
		}
	}
}

// Every form of a link to one video finds the same job with one request.
func TestTwitchVideoLinksFindOneJob(t *testing.T) {
	t.Parallel()

	const number = 2960555530
	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	started := clock.now().Add(-72 * time.Hour)
	for i, link := range []string{
		"https://www.twitch.tv/videos/2960555530",
		"https://m.twitch.tv/videos/2960555530?t=1h2m",
		"https://www.twitch.tv/ExampleStreamer/v/2960555530",
		"https://player.twitch.tv/?video=v2960555530",
		"https://www.twitch.tv/examplestreamer/schedule?vodID=2960555530",
	} {
		resolver := &tabResolver{fakeResolver: fakeResolver{
			infos: map[string]domain.Info{broadcastURL(number): pastBroadcast(number, "900", started)},
		}}
		jobs, err := (JobSubmitter{Store: store, Resolver: resolver}).Submit(t.Context(), []string{link}, Options{}, 0, 0)
		if err != nil || len(jobs) != 1 {
			t.Fatalf("%s: jobs = %+v, %v", link, jobs, err)
		}
		if job := jobs[0]; job.URL != broadcastURL(number) || !job.NotBefore.Equal(started) || job.Existing != (i > 0) {
			t.Errorf("%s: job = %s due %s, existing %t", link, job.URL, job.NotBefore, job.Existing)
		}
		if resolver.calls != 0 || len(resolver.probed) != 1 {
			t.Errorf("%s: %d listings and %d probes, want one probe", link, resolver.calls, len(resolver.probed))
		}
	}
}

func TestTwitchLinksGetTheRightJob(t *testing.T) {
	t.Parallel()

	const (
		clip    = "https://clips.twitch.tv/InventedClip-1"
		live    = watchedTwitch + "/live"
		number  = 2966646927
		running = "316341660369"
	)
	started := time.Date(2026, time.December, 23, 10, 22, 0, 0, time.UTC)
	highlight := pastBroadcast(number, "", started) // cut from an old stream
	recorded := runningBroadcast(number, running, started)
	recorded.KeptBySite = false // twitch.live: record
	stream := domain.Info{ID: running, Extractor: "twitch:stream", LiveStatus: "is_live", StreamID: running}
	for _, tt := range []struct {
		name      string
		link      string
		entries   []ports.Entry
		info      domain.Info
		probeErr  error
		want      domain.Job
		probes    int
		wantError bool
	}{
		{name: "running stream that is kept", link: live, entries: []ports.Entry{listedRunning(number)},
			info: runningBroadcast(number, running, started), probes: 1,
			want: domain.Job{URL: broadcastURL(number), Kind: domain.JobVideo, NotBefore: started, AwaitsEnd: true}},
		{name: "link to its video", link: broadcastURL(number), info: runningBroadcast(number, running, started), probes: 1,
			want: domain.Job{URL: broadcastURL(number), Kind: domain.JobVideo, NotBefore: started, AwaitsEnd: true}},
		{name: "running stream with twitch.live: record", link: live, entries: []ports.Entry{listedRunning(number)},
			info: recorded, probes: 1, want: domain.Job{URL: broadcastURL(number), Kind: domain.JobLive}},
		{name: "running stream that is not kept", link: live, entries: []ports.Entry{listedStream(running)},
			want: domain.Job{URL: directURL(running), Kind: domain.JobLive}},
		{name: "link to one stream", link: directURL(running),
			entries: []ports.Entry{{ID: running, URL: directURL(running), Kind: domain.JobLive}}, info: stream, probes: 1,
			want: domain.Job{URL: directURL(running), Kind: domain.JobLive}},
		{name: "link to a stream that is over", link: directURL(running),
			entries:  []ports.Entry{{ID: running, URL: directURL(running), Kind: domain.JobLive}},
			probeErr: domain.ErrNotLive, probes: 1, want: domain.Job{URL: directURL(running), Kind: domain.JobLive}},
		{name: "highlight", link: broadcastURL(number), info: highlight, probes: 1,
			want: domain.Job{URL: broadcastURL(number), Kind: domain.JobVideo}},
		{name: "clip", link: clip, info: domain.Info{ID: "1", Extractor: "twitch:clips", LiveStatus: "not_live"}, probes: 1,
			want: domain.Job{URL: clip, Kind: domain.JobVideo}},
		{name: "deleted video", link: broadcastURL(number), probeErr: domain.ErrUnavailable, probes: 1, wantError: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			address := tt.want.URL
			if tt.wantError {
				address = tt.link
			}
			resolver := &fakeResolver{
				entries:  map[string][]ports.Entry{tt.link: tt.entries},
				infos:    map[string]domain.Info{address: tt.info},
				probeErr: map[string]error{address: tt.probeErr},
			}
			jobs, err := (JobSubmitter{Store: openDispatchStore(t, time.Now), Resolver: resolver}).Submit(
				t.Context(), []string{tt.link}, Options{}, 0, 0)
			if len(resolver.probed) != tt.probes {
				t.Errorf("%d probes, want %d", len(resolver.probed), tt.probes)
			}
			if tt.wantError {
				if err == nil {
					t.Errorf("jobs = %+v, want an error", jobs)
				}
				return
			}
			if err != nil || len(jobs) != 1 {
				t.Fatalf("jobs = %+v, %v", jobs, err)
			}
			if got := jobs[0]; got.URL != tt.want.URL || got.Kind != tt.want.Kind ||
				!got.NotBefore.Equal(tt.want.NotBefore) || got.AwaitsEnd != tt.want.AwaitsEnd {
				t.Errorf("job = %s %s due %s, awaits end %t; want %+v", got.Kind, got.URL, got.NotBefore, got.AwaitsEnd, tt.want)
			}
		})
	}
}

// One offline channel in a list of links must not keep the others out of the
// queue. Alone it is an error, so that nobody waits for a job that is not there.
func TestAnOfflineChannelDoesNotStopTheOtherLinks(t *testing.T) {
	t.Parallel()

	const live = watchedTwitch + "/live"
	resolver := &tabResolver{
		errs:         map[string]error{live: domain.ErrNotLive},
		fakeResolver: fakeResolver{infos: map[string]domain.Info{videoURL: {LiveStatus: "not_live"}}},
	}
	submitter := JobSubmitter{Store: openDispatchStore(t, time.Now), Resolver: resolver}
	jobs, err := submitter.Submit(t.Context(), []string{live, videoURL}, Options{}, 0, 0)
	var left *UnqueuedLinksError
	if !errors.As(err, &left) || len(left.Links) != 1 || left.Links[0].URL != live || len(jobs) != 1 || jobs[0].URL != videoURL {
		t.Errorf("jobs = %+v, %v; want the other video, and the channel named", jobs, err)
	}
	if _, err := submitter.Submit(t.Context(), []string{live}, Options{}, 0, 0); err == nil {
		t.Error("an offline channel alone gave no error")
	}
}

// Twitch never says that a video is public, and that is no reason to refuse it.
func TestQueueArchivesATwitchVideo(t *testing.T) {
	t.Parallel()

	const number = 2960555530
	e := newEnv()
	info := pastBroadcast(number, "900", time.Now().Add(-48*time.Hour))
	e.resolver.entries[broadcastURL(number)] = []ports.Entry{{ID: info.ID, Extractor: info.Extractor, URL: info.WebpageURL}}
	e.resolver.infos[broadcastURL(number)], e.downloader.infos[broadcastURL(number)] = info, info
	archiver := e.archiver(t)
	store := openDispatchStore(t, time.Now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: broadcastURL(number)})
	d := Dispatcher{Store: store, Owner: "worker",
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}
	mustDispatch(t, &d)
	if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobDone || len(e.archive.uploaded) != 1 {
		t.Errorf("job = %s, %s: %s; want it archived", stored.State, stored.ErrorKind, stored.ErrorMessage)
	}
}
