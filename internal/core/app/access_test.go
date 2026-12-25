package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// accessCase is one line of the table in ADR-0018, without choices for closed
// videos.
type accessCase struct {
	availability string
	age          int
	login        bool
	// want is why the video is refused, nil when it is archived.
	want error
}

func (c accessCase) String() string {
	return fmt.Sprintf("availability=%q age=%d login=%t", c.availability, c.age, c.login)
}

// accessTable is every answer of a site, with and without the user's login.
func accessTable() []accessCase {
	var table []accessCase
	add := func(age int, anonymous, login error, answers ...string) {
		for _, answer := range answers {
			table = append(table, accessCase{answer, age, false, anonymous}, accessCase{answer, age, true, login})
		}
	}
	// Most sites do not say who may see a video.
	add(0, nil, nil, "", "public", "unlisted")
	add(18, errAgeLogin, nil, "", "public", "unlisted", "needs_auth")
	add(0, errAnyLogin, nil, "needs_auth")
	for _, age := range []int{0, 18} {
		add(age, domain.ErrMembersOnly, domain.ErrMembersOnly, "subscriber_only", "premium_only")
		// "invite_only" stands for any value that yt-dlp may add one day.
		add(age, domain.ErrPrivateContent, domain.ErrPrivateContent, "private", "invite_only", "Public")
	}
	return table
}

// What a video without a login waits for.
var (
	errAgeLogin = &waitsFor{domain.SessionNeed{AgeVerified: true}, domain.ErrAgeRestricted}
	errAnyLogin = &waitsFor{domain.SessionNeed{}, domain.ErrLoginRequired}
)

// waitsFor matches the error of a video that waits for a login.
type waitsFor struct {
	need  domain.SessionNeed
	cause error
}

func (w *waitsFor) Error() string { return "waits for a login: " + w.need.Kind() }

func (c accessCase) matches(err error) bool {
	want, waits := c.want.(*waitsFor) //nolint:errorlint // the table holds it as it is
	if !waits {
		return errors.Is(err, c.want)
	}
	var needed *domain.SessionNeededError
	return errors.As(err, &needed) && needed.Need.Kind() == want.need.Kind() && errors.Is(err, want.cause)
}

func (c accessCase) fetch() domain.FetchOptions {
	if c.login {
		return domain.FetchOptions{CookiesFile: "/session/cookies.txt"}
	}
	return domain.FetchOptions{}
}

func (c accessCase) apply(info *domain.Info) {
	info.Availability, info.AgeLimit = c.availability, c.age
}

// The same rule holds for a queued job, for `yt2aorg archive` and for a stream,
// before the download and again for the metadata that came with it.
func TestWhoMaySeeAVideoDecidesWhetherItIsArchived(t *testing.T) {
	t.Parallel()

	for _, tc := range accessTable() {
		t.Run(tc.String(), func(t *testing.T) {
			t.Parallel()

			t.Run("direct", func(t *testing.T) {
				e := newEnv()
				setInfo(e, tc.apply)
				report, err := e.archiver(t).Archive(t.Context(), videoURL, Options{Fetch: tc.fetch()})
				if err != nil {
					t.Fatal(err)
				}
				tc.check(t, report.Results[0].Err, len(e.downloader.downloaded), len(e.archive.uploaded))
			})
			t.Run("queued", func(t *testing.T) {
				e := newEnv()
				setInfo(e, tc.apply)
				job := runAccessJob(t, e, tc)
				tc.checkJob(t, job)
				if refused := tc.want != nil; (len(e.downloader.downloaded) == 0) != refused || (len(e.archive.uploaded) == 0) != refused {
					t.Errorf("%d downloads, %d uploads", len(e.downloader.downloaded), len(e.archive.uploaded))
				}
			})
			t.Run("queued, seen only after the download", func(t *testing.T) {
				e := newEnv()
				info := e.downloader.infos[videoURL]
				tc.apply(&info)
				e.downloader.infos[videoURL] = info
				job := runAccessJob(t, e, tc)
				tc.checkJob(t, job)
				if uploads := len(e.archive.uploaded); (uploads == 0) != (tc.want != nil) {
					t.Errorf("%d uploads, job = %+v", uploads, job)
				}
			})
			t.Run("live", func(t *testing.T) {
				result, recordings, uploads := recordAccessStream(t, tc)
				tc.check(t, result.Err, recordings, uploads)
			})
		})
	}
}

// check compares the outcome with the table. Nothing that is refused may be
// downloaded or published.
func (c accessCase) check(t *testing.T, err error, downloads, uploads int) {
	t.Helper()
	switch {
	case c.want == nil && (err != nil || downloads != 1 || uploads == 0):
		t.Errorf("not archived: %v, %d downloads, %d uploads", err, downloads, uploads)
	case c.want != nil && (!c.matches(err) || downloads != 0 || uploads != 0):
		t.Errorf("err = %v, want %v; %d downloads, %d uploads", err, c.want, downloads, uploads)
	}
}

func (c accessCase) checkJob(t *testing.T, job domain.Job) {
	t.Helper()
	state, kind := c.outcome()
	if job.State != state || job.ErrorKind != kind {
		t.Errorf("job is %s (%s), want %s (%s)", job.State, job.ErrorKind, state, kind)
	}
}

func (c accessCase) outcome() (domain.JobState, string) {
	want, waits := c.want.(*waitsFor) //nolint:errorlint // the table holds it as it is
	switch {
	case c.want == nil:
		return domain.JobDone, ""
	case waits:
		return domain.JobNeedsSession, "session_" + want.need.Kind()
	default:
		return domain.JobSkipped, jobErrorKind(c.want)
	}
}

func runAccessJob(t *testing.T, e *env, tc accessCase) domain.Job {
	t.Helper()
	store := openDispatchStore(t, time.Now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
	archiver := e.archiver(t)
	d := Dispatcher{
		Store: store, Owner: "worker", LeaseTTL: time.Minute, RuntimeFetch: tc.fetch(),
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil },
	}
	if handled, err := d.DispatchNext(t.Context()); err != nil || !handled {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	job, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func recordAccessStream(t *testing.T, tc accessCase) (result Result, recordings, uploads int) {
	t.Helper()
	store := openDispatchStore(t, time.Now)
	job := mustDispatchEnqueue(t, store, domain.Job{Kind: domain.JobLive, URL: "https://youtube.com/watch?v=live1"})
	info := livePublicInfo(job.URL)
	tc.apply(&info)
	recorder := &fakeLiveRecorder{batches: [][]int{{1}}}
	archive := &liveArchive{files: make(map[string]bool)}
	runner := LiveArchiver{
		Job: job, Recorder: recorder, Archive: archive, Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(),
		Resolver: &fakeResolver{infos: map[string]domain.Info{job.URL: info}},
	}
	report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{Fetch: tc.fetch()})
	if err != nil || len(report.Results) != 1 {
		t.Fatalf("report = %+v, err = %v", report, err)
	}
	return report.Results[0], len(recorder.requests), len(archive.uploads)
}

// A watched channel follows the rule as well: what only signed-in users see is
// queued when the server has a login, once.
func TestObserverArchivesLoginVideosWithALogin(t *testing.T) {
	t.Parallel()

	for _, login := range []bool{false, true} {
		h := newObserverHarness(t, nil)
		if login {
			h.observer.Fetch.CookiesFile = "/session/cookies.txt"
		}
		video := observedUpload("video000001", h.now)
		video.phases = []sitePhase{{from: h.now, availability: "needs_auth"}}
		h.site.videos = []*siteVideo{video}
		h.scan(0)
		if !login {
			h.wantState("video000001", "needs_auth")
			h.wantJobs("")
			continue
		}
		h.wantJobs("video/queued")
		h.jobs.jobs[0].State = domain.JobDone
		changes := 0
		for range 10 {
			changes += h.scan(24 * time.Hour).Changes
		}
		h.wantJobs("video/done")
		if changes != 0 {
			t.Errorf("%d changes reported for a video that did not change", changes)
		}
		if state := h.state("video000001"); restrictedVideo(state) || openVideo(state) {
			t.Errorf("an archived video is counted as %q", state)
		}
	}
}

var _ ports.Resolver = (*fakeResolver)(nil)
