package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// indexArchive is archive.org with its search over many videos. It counts the
// questions.
type indexArchive struct {
	*fakeArchive
	mu sync.Mutex
	// finds are the identifiers that were looked up one by one, and searches the
	// numbers of videos that were looked for together.
	finds    []string
	searches []int
	// unsure are identifiers that a search does not settle.
	unsure    map[string]bool
	searchErr error
	findErrs  map[string]error
}

func (a *indexArchive) Find(ctx context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.finds = append(a.finds, testIdentifier(info))
	if err := a.findErrs[testIdentifier(info)]; err != nil {
		return domain.ExistingItem{}, false, err
	}
	return a.fakeArchive.Find(ctx, info)
}

func (a *indexArchive) FindMany(_ context.Context, infos []domain.Info) ([]ports.ArchiveHit, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.searches = append(a.searches, len(infos))
	hits := make([]ports.ArchiveHit, len(infos))
	for i, info := range infos {
		id := testIdentifier(info)
		item, found := a.existing[id]
		switch {
		case a.searchErr != nil || a.unsure[id] || found && !item.HasMedia:
			hits[i].Unsure = true
		case found:
			hits[i].Item = &item
		}
	}
	return hits, a.searchErr
}

func (a *indexArchive) hold(ids ...string) {
	for _, id := range ids {
		a.existing["youtube-"+id] = domain.ExistingItem{Identifier: "youtube-" + id, HasMedia: true}
	}
}

// videoID returns the ID of the n-th invented video.
func videoID(n int) string { return fmt.Sprintf("video%06d", n) }

func watch(id string) string { return "https://www.youtube.com/watch?v=" + id }

// indexEnv is a channel of count videos and an archive that can be searched.
func indexEnv(count int) (*env, *indexArchive) {
	e := newEnv()
	e.resolver.entries[channelURL] = nil
	for n := range count {
		id := videoID(n)
		info := testInfo(id, watch(id))
		e.resolver.infos[info.WebpageURL], e.downloader.infos[info.WebpageURL] = info, info
		e.resolver.entries[channelURL] = append(e.resolver.entries[channelURL],
			ports.Entry{ID: id, Extractor: "youtube", URL: info.WebpageURL, Title: "Listed " + id})
	}
	return e, &indexArchive{fakeArchive: e.archive, unsure: map[string]bool{}, findErrs: map[string]error{}}
}

func (e *env) indexed(t *testing.T, archive *indexArchive) *Archiver {
	t.Helper()
	a := e.archiver(t)
	a.Store = archive
	return a
}

// contacts are all requests to the video's site.
func (e *env) contacts() int { return len(e.resolver.probed) + len(e.downloader.downloaded) }

// noSite fails the test when the site of a video is contacted.
type noSite struct{ t *testing.T }

func (s noSite) Entries(_ context.Context, url string, _ domain.FetchOptions) ([]ports.Entry, error) {
	s.t.Errorf("the site was asked to list %s", url)
	return nil, domain.ErrBotCheck
}

func (s noSite) Probe(_ context.Context, url string, _ domain.FetchOptions) (domain.Info, error) {
	s.t.Errorf("the site was asked about %s", url)
	return domain.Info{}, domain.ErrBotCheck
}

// Every form of a YouTube link names its video, so archive.org answers without
// the site: also for a video that was removed there.
func TestArchivedVideoNeedsNoRequestToItsSite(t *testing.T) {
	const id = "aaaaaaaaaaa"
	for _, link := range []string{
		watch(id), "https://youtu.be/" + id, "https://www.youtube.com/shorts/" + id, "https://www.youtube.com/live/" + id,
		"https://m.youtube.com/watch?v=" + id + "&list=PL123&t=5", "https://www.youtube.com/embed/" + id,
	} {
		e, archive := indexEnv(0)
		archive.hold(id)
		a := e.indexed(t, archive)
		a.Resolver = noSite{t}
		rep, err := a.ArchiveMany(t.Context(), []string{link}, Options{})
		if err != nil || len(rep.Results) != 1 {
			t.Fatalf("%s: %+v, %v", link, rep, err)
		}
		res := rep.Results[0]
		if res.Status != StatusSkipped || !errors.Is(res.Err, domain.ErrAlreadyArchived) || res.ItemURL != itemURL("youtube-"+id) {
			t.Errorf("%s: %+v", link, res)
		}
	}
}

// A queued video costs one look at its page: the link names the video, and the
// download starts from what that look returned.
func TestNewVideoIsReadOnce(t *testing.T) {
	e, archive := indexEnv(0)
	a := e.indexed(t, archive)
	resolver := &failingResolver{fakeResolver: e.resolver}
	downloader := &probedDownloader{fakeDownloader: e.downloader}
	a.Resolver, a.Downloader = resolver, downloader
	rep, err := a.ArchiveMany(t.Context(), []string{videoURL}, Options{})
	if err != nil || rep.Count(StatusDone) != 1 {
		t.Fatalf("report = %+v, %v", rep, err)
	}
	if len(resolver.calls) != 0 || len(e.resolver.probed) != 1 {
		t.Errorf("listed %v and read %v, want one look", resolver.calls, e.resolver.probed)
	}
	if !slices.Equal(downloader.loaded, []string{"aaaaaaaaaaa"}) || downloader.fresh != 0 {
		t.Errorf("downloads from the metadata: %v, without: %d", downloader.loaded, downloader.fresh)
	}
}

// probedDownloader can start a download from metadata.
type probedDownloader struct {
	*fakeDownloader
	loaded []string
	fresh  int
}

func (d *probedDownloader) Download(ctx context.Context, url, dir string, opts domain.FetchOptions) (ports.Download, error) {
	d.fresh++
	return d.fakeDownloader.Download(ctx, url, dir, opts)
}

func (d *probedDownloader) DownloadProbed(
	ctx context.Context, url string, info domain.Info, dir string, opts domain.FetchOptions,
) (ports.Download, error) {
	d.loaded = append(d.loaded, info.ID)
	return d.fakeDownloader.Download(ctx, url, dir, opts)
}

// Media links grow old, and so does the knowledge that a video is public.
func TestOldMetadataIsReadAgain(t *testing.T) {
	const other = "https://vimeo.com/1"
	info := domain.Info{ID: "1", Extractor: "vimeo", WebpageURL: other, FilesizeApprox: 100, Raw: []byte(`{}`)}
	for name, test := range map[string]struct {
		age     time.Duration
		reads   int
		loaded  int
		waiting time.Duration
	}{
		"just listed":     {reads: 0, loaded: 1},
		"listed long ago": {age: probeLifetime + time.Second, reads: 1, loaded: 1},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv()
			e.resolver.infos[other], e.downloader.infos[other] = info, info
			downloader := &probedDownloader{fakeDownloader: e.downloader}
			a := e.archiver(t)
			a.Downloader = downloader
			j := newJob(other, ports.Entry{ID: "1", Extractor: "vimeo", URL: other, Info: &info}, domain.FetchOptions{}, 1)
			j.probed.at = time.Now().Add(-test.age)
			rep, err := a.runJobs(t.Context(), []job{j}, nil, Options{})
			if err != nil || rep.Count(StatusDone) != 1 {
				t.Fatalf("report = %+v, %v", rep, err)
			}
			if len(e.resolver.probed) != test.reads || len(downloader.loaded) != test.loaded {
				t.Errorf("read %v, loaded %v", e.resolver.probed, downloader.loaded)
			}
		})
	}
	e := newEnv()
	downloader := &probedDownloader{fakeDownloader: e.downloader}
	a := e.archiver(t)
	a.Downloader = downloader
	old := &probedInfo{info: testInfo("aaaaaaaaaaa", videoURL), at: time.Now().Add(-probeLifetime)}
	if _, err := a.fetch(t.Context(), videoURL, t.TempDir(), Options{probed: old}); err != nil || downloader.fresh != 1 {
		t.Errorf("a download after a long wait: %v, read again %d times", err, downloader.fresh)
	}
}

// The pause belongs to the requests to a site. Between archived videos there is
// none, and neither before the first one that has to be fetched.
func TestNoPauseForArchivedVideos(t *testing.T) {
	e, archive := indexEnv(8)
	archive.hold(videoID(0), videoID(1), videoID(3), videoID(4), videoID(6))
	a := e.indexed(t, archive)
	a.Resolver = &failingResolver{fakeResolver: e.resolver, fail: map[string]error{"no shorts": domain.ErrSectionMissing}}
	var pauses []int
	a.Pause = func(context.Context) error { pauses = append(pauses, e.contacts()); return nil }
	rep, err := a.ArchiveMany(t.Context(), []string{channelURL, "no shorts"}, Options{Collection: "c"})
	if err != nil || rep.Count(StatusDone) != 3 || rep.Count(StatusSkipped)+rep.Count(StatusFailed) != 6 {
		t.Fatalf("report = %v, %v", statuses(rep), err)
	}
	if !slices.Equal(pauses, []int{2, 4}) {
		t.Errorf("pauses after %v contacts, want one between two fetched videos", pauses)
	}
	if !slices.Equal(archive.searches, []int{8}) || slices.Contains(archive.finds, "youtube-"+videoID(0)) {
		t.Errorf("searches %v, single looks %v", archive.searches, archive.finds)
	}
	// The number of archived videos is told before the first video is touched.
	if at := slices.IndexFunc(e.events, func(ev Event) bool { return ev.Kind == EventArchived || ev.Kind == EventChecking }); at < 0 ||
		e.events[at].Kind != EventArchived || e.events[at].Count != 5 || e.events[at].Total != 8 {
		t.Errorf("events = %+v", e.events)
	}

	// One link after the other, looked up one by one.
	e, archive = indexEnv(0)
	archive.hold("aaaaaaaaaaa")
	a = e.indexed(t, archive)
	a.Pause = func(context.Context) error { t.Error("paused although one site was contacted once"); return nil }
	rep, err = a.ArchiveMany(t.Context(), []string{videoURL, video2URL}, Options{Collection: "c"})
	if err != nil || !slices.Equal(statuses(rep), []Status{StatusSkipped, StatusDone}) {
		t.Fatalf("report = %v, %v", statuses(rep), err)
	}
}

// After a bot check nothing more is requested from the site, but what archive.org
// has is still reported as archived and not as blocked.
func TestArchivedVideosAreFoundDuringABotCheck(t *testing.T) {
	for name, search := range map[string]error{"search works": nil, "search is down": errors.New("search is down")} {
		t.Run(name, func(t *testing.T) {
			e, archive := indexEnv(6)
			archive.searchErr = search
			archive.hold(videoID(1), videoID(4))
			e.resolver.probeErr = map[string]error{watch(videoID(0)): domain.ErrBotCheck}
			rep, err := e.indexed(t, archive).ArchiveMany(t.Context(), []string{channelURL}, Options{Collection: "c"})
			want := []Status{StatusBlocked, StatusSkipped, StatusBlocked, StatusBlocked, StatusSkipped, StatusBlocked}
			if err != nil || !slices.Equal(statuses(rep), want) {
				t.Fatalf("statuses = %v, %v; want %v", statuses(rep), err, want)
			}
			if e.contacts() != 1 {
				t.Errorf("%d requests to the site after its bot check", e.contacts()-1)
			}
		})
	}
	// The bot check of a listing stops the links after it in the same way.
	e, archive := indexEnv(0)
	archive.hold("bbbbbbbbbbb")
	a := e.indexed(t, archive)
	a.Resolver = &failingResolver{fakeResolver: e.resolver, fail: map[string]error{"list": domain.ErrBotCheck}}
	rep, err := a.ArchiveMany(t.Context(), []string{"list", videoURL, video2URL, "other"}, Options{Collection: "c"})
	want := []Status{StatusBlocked, StatusBlocked, StatusSkipped, StatusBlocked}
	if err != nil || !slices.Equal(statuses(rep), want) || e.contacts() != 0 {
		t.Fatalf("statuses = %v, %v with %d contacts; want %v", statuses(rep), err, e.contacts(), want)
	}
}

// Only a limited number of videos is looked up one by one after a block.
func TestLooksAfterABlockAreLimited(t *testing.T) {
	e, archive := indexEnv(lookAfterBlock + 20)
	archive.searchErr = errors.New("search is down")
	e.resolver.probeErr = map[string]error{watch(videoID(0)): domain.ErrBotCheck}
	rep, err := e.indexed(t, archive).ArchiveMany(t.Context(), []string{channelURL}, Options{Collection: "c"})
	if err != nil || rep.Count(StatusBlocked) != lookAfterBlock+20 || len(archive.finds) != lookAfterBlock+1 {
		t.Fatalf("%d blocked after %d looks, %v", rep.Count(StatusBlocked), len(archive.finds), err)
	}
}

// An item without media is a question for the user and never an archived video.
func TestIncompleteItemsStayIncomplete(t *testing.T) {
	e, archive := indexEnv(6)
	archive.existing["youtube-"+videoID(2)] = domain.ExistingItem{Identifier: "youtube-" + videoID(2)}
	rep, err := e.indexed(t, archive).ArchiveMany(t.Context(), []string{channelURL}, Options{Collection: "c"})
	if err != nil || rep.Results[2].Status != StatusBlocked || !errors.Is(rep.Results[2].Err, domain.ErrIncompleteItem) || rep.Count(StatusDone) != 5 {
		t.Fatalf("statuses = %v, %v, third: %v", statuses(rep), err, rep.Results[2].Err)
	}
	rep, err = e.indexed(t, archive).ArchiveMany(t.Context(), []string{watch(videoID(2))}, Options{FillIncomplete: true})
	if err != nil || rep.Count(StatusDone) != 1 {
		t.Errorf("filling it: %v, %v", statuses(rep), err)
	}
}

func entriesOf(ids ...string) []ports.Entry {
	entries := make([]ports.Entry, len(ids))
	for i, id := range ids {
		entries[i] = ports.Entry{ID: id, Extractor: "youtube", URL: watch(id)}
	}
	return entries
}

// knownIDs are the IDs of 40 videos, and an archive that is asked about them.
func knownIDs() ([]string, *indexArchive, ArchivedVideos) {
	ids := make([]string, 40)
	for n := range ids {
		ids[n] = videoID(n)
	}
	e, archive := indexEnv(0)
	return ids, archive, ArchivedVideos{Archive: archive, Items: e.items}
}

func TestArchivedVideosAmong(t *testing.T) {
	ids, archive, known := knownIDs()
	archive.hold(ids[1], ids[7], ids[8])
	archive.unsure["youtube-"+ids[7]] = true
	found, err := known.Among(t.Context(), entriesOf(ids...))
	if err != nil || len(found) != 3 || found[7].Identifier != "youtube-"+ids[7] {
		t.Fatalf("found = %v, %v", found, err)
	}
	if !slices.Equal(archive.searches, []int{40}) || !slices.Equal(archive.finds, []string{"youtube-" + ids[7]}) {
		t.Errorf("searches %v, single looks %v", archive.searches, archive.finds)
	}

	// Few videos are looked up exactly.
	archive.searches, archive.finds = nil, nil
	if found, err := known.Among(t.Context(), entriesOf(ids[0], ids[1])); err != nil || len(found) != 1 || len(archive.searches) != 0 {
		t.Errorf("two videos: %v, %v, searches %v", found, err, archive.searches)
	}

	// An item without media is not the archived video.
	archive.existing["youtube-"+ids[2]] = domain.ExistingItem{Identifier: "youtube-" + ids[2]}
	if found, err := known.Among(t.Context(), entriesOf(ids[2])); err != nil || len(found) != 0 {
		t.Errorf("item without media: %v, %v", found, err)
	}

	// A name taken from a file does not tell which video it is.
	archive.existing["generic-video"] = domain.ExistingItem{Identifier: "generic-video", HasMedia: true}
	if found, err := known.Among(t.Context(), []ports.Entry{{ID: "video", Extractor: "generic", URL: "https://a.example/video.mp4"}}); err != nil || len(found) != 0 {
		t.Errorf("file name: %v, %v", found, err)
	}
	if found, err := (ArchivedVideos{}).Among(t.Context(), entriesOf(ids...)); err != nil || len(found) != 0 {
		t.Errorf("zero value: %v, %v", found, err)
	}
}

func TestArchivedVideosAmongDuringAnOutage(t *testing.T) {
	ids, archive, known := knownIDs()
	archive.hold(ids[1])
	down := errors.New("archive.org is down")
	for _, id := range ids[:3] {
		archive.findErrs["youtube-"+id] = down
	}
	if found, err := known.Among(t.Context(), entriesOf(ids[:3]...)); !errors.Is(err, down) || len(found) != 0 || len(archive.finds) != maxArchiveFailures {
		t.Errorf("outage: %v, %v after %d looks", found, err, len(archive.finds))
	}
	archive.findErrs = map[string]error{"youtube-" + ids[0]: domain.ErrIdentifierTaken}
	if found, err := known.Among(t.Context(), entriesOf(ids[0], ids[1])); err != nil || len(found) != 1 {
		t.Errorf("another video under the same name: %v, %v", found, err)
	}
	archive.searchErr, archive.finds = down, nil
	if found, err := known.Among(t.Context(), entriesOf(ids...)); !errors.Is(err, down) || len(found) != 0 || len(archive.finds) != 0 {
		t.Errorf("failed search: %v, %v, %d single looks", found, err, len(archive.finds))
	}
}

// archivedDispatcher has the video of videoURL in its queue and runs it with the real archiver.
func archivedDispatcher(t *testing.T, a *Archiver, now time.Time) (*Dispatcher, func() domain.Job) {
	t.Helper()
	store := openDispatchStore(t, func() time.Time { return now })
	job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
	d := &Dispatcher{
		Store: store, Owner: "worker", LeaseTTL: time.Minute, Now: func() time.Time { return now }, Cooldown: &SiteCooldown{},
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return a, nil },
	}
	return d, func() domain.Job { t.Helper(); return mustGetJob(t, store, job.ID) }
}

func TestDispatcherSkipsArchivedVideosWithoutTheSite(t *testing.T) {
	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	for name, paused := range map[string]bool{"site is free": false, "site is paused": true} {
		t.Run(name, func(t *testing.T) {
			e, archive := indexEnv(0)
			archive.hold("aaaaaaaaaaa")
			a := e.indexed(t, archive)
			a.Resolver = noSite{t}
			d, stored := archivedDispatcher(t, a, now)
			d.Pacer = &SitePacer{}
			d.Pause = func(context.Context) error { t.Error("paused before an archived video"); return nil }
			if err := d.Pacer.wait(t.Context(), "youtube.com", d.Pause); err != nil {
				t.Fatal(err)
			}
			if paused {
				d.pauseSite(t.Context(), videoURL, now.Add(time.Hour))
			}
			if handled, err := d.DispatchNext(t.Context()); err != nil || !handled {
				t.Fatalf("handled %t, %v", handled, err)
			}
			if job := stored(); job.State != domain.JobSkipped || job.ErrorKind != "already_archived" || !strings.HasSuffix(job.ItemURL, "youtube-aaaaaaaaaaa") {
				t.Fatalf("job = %+v", job)
			}
		})
	}
}

// A video that is not archived still waits for the site, and the answer of the
// archive is not asked for twice around the pause.
func TestDispatcherKeepsThePauseForNewVideos(t *testing.T) {
	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	e, archive := indexEnv(0)
	a := e.indexed(t, archive)
	d, stored := archivedDispatcher(t, a, now)
	until := now.Add(time.Hour)
	d.pauseSite(t.Context(), videoURL, until)
	if _, err := d.DispatchNext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if job := stored(); job.State != domain.JobQueued || !job.NotBefore.Equal(until) || job.Attempts != 0 || job.ErrorKind != "bot_check" || e.contacts() != 0 {
		t.Fatalf("job during the pause = %+v with %d contacts", job, e.contacts())
	}

	e, archive = indexEnv(0)
	a = e.indexed(t, archive)
	info := e.resolver.infos[videoURL]
	info.Availability = "public"
	e.resolver.infos[videoURL], e.downloader.infos[videoURL] = info, info
	d, stored = archivedDispatcher(t, a, now)
	d.lastSite = "youtube.com"
	pauses := 0
	d.Pause = func(context.Context) error { pauses++; return nil }
	if _, err := d.DispatchNext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if job := stored(); job.State != domain.JobDone || pauses != 1 || len(archive.finds) != 1 {
		t.Fatalf("job = %+v after %d pauses and %d looks at the archive", job, pauses, len(archive.finds))
	}
}

// Only a certain answer ends a job early. When archive.org does not answer, or the
// item raises a question, the job waits for its site as before.
func TestDispatcherSettlesOnlyCertainAnswers(t *testing.T) {
	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	for name, prepare := range map[string]func(*indexArchive){
		"no answer": func(a *indexArchive) { a.findErrs["youtube-aaaaaaaaaaa"] = errors.New("archive.org is down") },
		"item without media": func(a *indexArchive) {
			a.existing["youtube-aaaaaaaaaaa"] = domain.ExistingItem{Identifier: "youtube-aaaaaaaaaaa"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, archive := indexEnv(0)
			prepare(archive)
			a := e.indexed(t, archive)
			a.Resolver = noSite{t}
			d, stored := archivedDispatcher(t, a, now)
			until := now.Add(time.Hour)
			d.pauseSite(t.Context(), videoURL, until)
			if _, err := d.DispatchNext(t.Context()); err != nil {
				t.Fatal(err)
			}
			if job := stored(); job.State != domain.JobQueued || !job.NotBefore.Equal(until) || job.Attempts != 0 {
				t.Errorf("job = %+v", job)
			}
		})
	}
}

// A recording starts at once: a pause would lose a part of the stream. The videos
// after it keep the pause.
func TestDispatcherStartsRecordingsWithoutAPause(t *testing.T) {
	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	mustDispatchEnqueue(t, store, domain.Job{URL: "https://www.twitch.tv/one", Kind: domain.JobLive})
	pauses, runs := 0, 0
	d := &Dispatcher{
		Store: store, Owner: "worker", LeaseTTL: time.Minute, Now: func() time.Time { return now }, Pacer: &SitePacer{},
		Pause: func(context.Context) error { pauses++; return nil },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(_ context.Context, urls []string, _ Options) (Report, error) {
				runs++
				return Report{Results: []Result{{URL: urls[0], Status: StatusDone}}}, nil
			}), nil
		},
	}
	d.Pacer.pass("twitch.tv")
	if _, err := d.DispatchNext(t.Context()); err != nil || runs != 1 || pauses != 0 {
		t.Fatalf("recording: %v, %d runs after %d pauses", err, runs, pauses)
	}
	d.Pacer = &SitePacer{}
	now = now.Add(time.Minute)
	for _, job := range []domain.Job{{URL: "https://www.twitch.tv/two", Kind: domain.JobLive}, {URL: "https://www.twitch.tv/videos/1"}} {
		mustDispatchEnqueue(t, store, job)
		now = now.Add(time.Second)
		if _, err := d.DispatchNext(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if runs != 3 || pauses != 1 {
		t.Errorf("%d runs with %d pauses, want 3 with one before the video", runs, pauses)
	}
}

// An answer from before another upload, or from long ago, is asked for again.
func TestAbsenceIsForgotten(t *testing.T) {
	var l absences
	l.note(videoURL, 1)
	if l.take(video2URL, 1) || l.take(videoURL, 2) || l.take(videoURL, 1) {
		t.Error("an answer about another video, from before an upload or for the second time was used")
	}
	l.note(videoURL, 1)
	if !l.take(videoURL, 1) {
		t.Error("a fresh answer was not used")
	}
	l.note(videoURL, 1)
	l.seen[videoURL] = absence{at: time.Now().Add(-absenceLifetime), uploads: 1}
	if l.take(videoURL, 1) {
		t.Error("an old answer was used")
	}
	l.seen[videoURL] = absence{at: time.Now().Add(-2 * absenceLifetime)}
	if l.note(video2URL, 1); len(l.seen) != 1 {
		t.Errorf("old answers are kept: %v", l.seen)
	}
}
