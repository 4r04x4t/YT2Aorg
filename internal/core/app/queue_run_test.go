package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// queueRunHarness is a queue whose videos answer with the errors in answers, one
// per attempt, and then succeed.
type queueRunHarness struct {
	*QueueRun
	t       *testing.T
	clock   *testClock
	store   *sqlstore.Store
	answers map[string][]error
	started []string
	told    []string
	// owners are the users on whose behalf the sites were asked.
	owners []domain.Owner
	// ready is a video that is on the disk already.
	ready string
}

func newQueueRun(t *testing.T, urls ...string) *queueRunHarness {
	t.Helper()
	h := &queueRunHarness{t: t, clock: newTestClock(), answers: map[string][]error{}}
	h.store = openDispatchStore(t, h.clock.now)
	for _, url := range urls {
		h.add(domain.Job{URL: url})
	}
	h.QueueRun = &QueueRun{
		Store: h.store, MaxWait: 35 * time.Minute,
		Dispatcher: &Dispatcher{
			Owner: "worker", Now: h.clock.now, Wait: h.clock.wait, Hold: &QueueHold{}, Cooldown: &SiteCooldown{},
			Jitter: func(time.Duration) time.Duration { return 0 }, RunnerFactory: h.runner,
		},
		OnStep: func(s QueueStep) {
			if s.Kind == EventUploading {
				h.tell("%d/%d uploads %s", s.Number, s.Total, s.Title)
			}
		},
		OnOutcome: func(o QueueOutcome) { h.tell("%s is %s %s", shortName(o.Job.URL), o.Job.State, o.Result.Status) },
		OnWait: func(next domain.Job, until time.Time) {
			h.tell("waits %s for %s", until.Sub(h.clock.now()), shortName(next.URL))
		},
	}
	return h
}

func shortName(url string) string { return url[strings.LastIndex(url, "/")+1:] }

func (h *queueRunHarness) add(job domain.Job) {
	h.t.Helper()
	h.clock.advance(time.Second)
	mustDispatchEnqueue(h.t, h.store, job)
}

func (h *queueRunHarness) tell(format string, args ...any) {
	h.told = append(h.told, fmt.Sprintf(format, args...))
}

func (h *queueRunHarness) runner(_ context.Context, _ domain.Job, _ func(Event)) (ArchiveJobRunner, error) {
	return dispatchRunnerFunc(func(ctx context.Context, urls []string, opts Options) (Report, error) {
		url := urls[0]
		h.started = append(h.started, shortName(url))
		h.owners = append(h.owners, opts.Visit.Owner())
		opts.OnEvent(Event{Kind: EventChecking, URL: url})
		if left := h.answers[url]; len(left) > 0 {
			h.answers[url] = left[1:]
			if ctx.Err() != nil {
				return Report{}, ctx.Err()
			}
			return Report{Results: []Result{ResultFor(url, left[0])}}, nil
		}
		for _, kind := range []EventKind{EventDownloading, EventUploading, EventVerifying} {
			if kind == EventDownloading && h.ready == url {
				continue
			}
			opts.OnEvent(Event{Kind: kind, URL: url, Title: "Title of " + shortName(url)})
		}
		return doneReport(url), nil
	}), nil
}

func (h *queueRunHarness) run(ctx context.Context) QueueReport {
	h.t.Helper()
	report, err := h.Run(ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	return report
}

func (h *queueRunHarness) wantTold(want ...string) {
	h.t.Helper()
	if !slices.Equal(h.told, want) {
		h.t.Errorf("told:\n  %s\nwant:\n  %s", strings.Join(h.told, "\n  "), strings.Join(want, "\n  "))
	}
}

const siteA, siteB = "https://a.example/", "https://b.example/"

func TestQueueRunArchivesEverythingAndEnds(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1", siteA+"2")
	h.answers[siteA+"2"] = []error{domain.ErrAgeRestricted}
	report := h.run(t.Context())
	if report.End != QueueFinished || report.Count(StatusDone) != 1 || len(report.Results) != 2 || report.Left.Videos != 0 {
		t.Errorf("report = %+v", report)
	}
	h.wantTold("1/2 uploads Title of 1", "1 is done done", "2 is blocked blocked")
}

// The rules for who may see a video are those of the server's queue. The logins of one
// user are never used for the videos of another.
func TestQueueRunAsksForTheUserOfEachJob(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"own")
	h.add(domain.Job{URL: siteA + "bot-user", UserID: 7})
	h.run(t.Context())
	if want := []domain.Owner{domain.OwnerOf(0), domain.OwnerOf(7)}; !slices.Equal(h.owners, want) {
		t.Errorf("asked for %v, want %v", h.owners, want)
	}
}

// A video that needs a login is no failure to repeat. It waits in the queue until its
// user adds one, and the run says so.
func TestQueueRunLeavesVideosThatNeedALogin(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1", siteA+"2")
	h.answers[siteA+"1"] = []error{&domain.SessionNeededError{Site: "a.example", Need: domain.SessionNeed{AgeVerified: true}, Cause: domain.ErrAgeRestricted}}
	report := h.run(t.Context())
	if report.End != QueueFinished || report.Count(StatusBlocked) != 1 || report.Count(StatusDone) != 1 || report.Left.Videos != 0 || report.Left.NeedSession != 1 {
		t.Errorf("report = %+v", report)
	}
	h.wantTold("1 is needs_session blocked", "2/2 uploads Title of 2", "2 is done done")
}

// Nobody knows when a stream ends, and a run that waits for it would never end. The
// other videos are archived first, also those that have to wait a little.
func TestQueueRunDoesNotWaitForTheEndOfAStream(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"stream", siteB+"1")
	h.answers[siteA+"stream"] = []error{ErrLiveKept}
	h.answers[siteB+"1"] = []error{errors.New("connection reset")}
	report := h.run(t.Context())
	if report.End != QueueWaits || report.Count(StatusDone) != 1 || report.Left.Videos != 1 || report.Left.Next.ErrorKind != "live_not_finished" {
		t.Errorf("report = %+v", report)
	}
	if want := []string{"stream", "1", "1"}; !slices.Equal(h.started, want) {
		t.Errorf("started %v, want %v", h.started, want)
	}
	h.clock.advance(5 * time.Hour)
	again := *h.QueueRun
	again.report = QueueReport{}
	if report, err := again.Run(t.Context()); err != nil || report.End != QueueFinished || report.Count(StatusDone) != 1 {
		t.Errorf("after the end of the stream: %+v, %v", report, err)
	}
}

// settledRunner is a runner whose videos archive.org has already.
type settledRunner struct{ ArchiveJobRunner }

func (settledRunner) Settled(_ context.Context, url string, _ Options) (Report, bool) {
	return Report{Results: []Result{{URL: url, Status: StatusSkipped, Err: domain.ErrAlreadyArchived}}}, true
}

// What archive.org has is found out without a request to the site, also while that is
// left alone, and the run reports it like any other video.
func TestQueueRunAsksTheArchiveFirst(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, videoURL)
	h.Dispatcher.RunnerFactory = func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
		return settledRunner{dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
			t.Error("the site was asked")
			return Report{}, nil
		})}, nil
	}
	if err := h.store.PauseSite(t.Context(), "youtube.com", h.clock.now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	report := h.run(t.Context())
	if report.End != QueueFinished || report.Count(StatusSkipped) != 1 {
		t.Errorf("report = %+v", report)
	}
	h.wantTold("watch?v=aaaaaaaaaaa is skipped skipped")
}

// A full disk stops the run, but not a video that is on the disk already: it needs no
// room and makes some.
func TestQueueRunOnAFullDisk(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1", siteA+"2", siteA+"3")
	jobs, err := h.store.List(t.Context(), domain.JobFilter{Query: siteA + "3"}, domain.JobPage{})
	if err != nil || len(jobs) != 1 {
		t.Fatal(jobs, err)
	}
	h.ready = siteA + "3"
	h.Dispatcher.Downloaded = func() []string { return []string{jobs[0].ID} }
	h.answers[siteA+"1"] = []error{domain.ErrDiskFull, domain.ErrDiskFull}
	report := h.run(t.Context())
	if report.End != QueueHeld || report.Problem != "disk_full" || report.Left.Videos != 2 || !slices.Equal(h.started, []string{"1", "3", "1"}) {
		t.Errorf("report = %+v, started %v", report, h.started)
	}

	h = newQueueRun(t, siteA+"1", siteA+"2")
	h.answers[siteA+"1"] = []error{domain.ErrDiskFull}
	if report := h.run(t.Context()); report.End != QueueHeld || len(h.started) != 1 || slices.Contains(h.clock.recorded(), diskFullPause) {
		t.Errorf("report = %+v, started %v, waited %v", report, h.started, h.clock.recorded())
	}
}

func TestQueueRunOfAnEmptyQueueEndsAtOnce(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t)
	if report := h.run(t.Context()); report.End != QueueFinished || len(h.clock.waits) != 0 {
		t.Errorf("report = %+v after waits %v", report, h.clock.waits)
	}
}

// A short pause is waited for. The attempts of a failing video end one day.
func TestQueueRunTriesAgain(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1")
	broken := errors.New("connection reset")
	h.answers[siteA+"1"] = []error{broken}
	if report := h.run(t.Context()); report.End != QueueFinished || report.Count(StatusDone) != 1 {
		t.Errorf("report = %+v", report)
	}
	h.wantTold("1 is queued failed", "waits 30s for 1", "1/1 uploads Title of 1", "1 is done done")

	h = newQueueRun(t, siteA+"1")
	h.answers[siteA+"1"] = slices.Repeat([]error{broken}, 20)
	report := h.run(t.Context())
	if report.End != QueueFinished || report.Count(StatusFailed) != 1 || len(h.started) != defaultMaxAttempts {
		t.Errorf("report = %+v after %d attempts", report, len(h.started))
	}
}

// After a bot check nobody asks the site again, and nobody waits for hours.
// Videos of other sites are still archived, and a new run keeps the pause.
func TestQueueRunEndsAfterABotCheck(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1", siteA+"2", siteB+"3", siteA+"4")
	h.answers[siteA+"1"] = []error{domain.ErrBotCheck}
	report := h.run(t.Context())
	if report.End != QueueWaits || report.Left.Videos != 3 || report.Left.Next.ErrorKind != "bot_check" {
		t.Errorf("report = %+v", report)
	}
	if pause := report.Left.NextAt.Sub(h.clock.now()); pause < 50*time.Minute || pause > time.Hour {
		t.Errorf("the pause is %s, want about an hour", pause)
	}
	if want := []string{"1", "3"}; !slices.Equal(h.started, want) {
		t.Errorf("started %v, want %v", h.started, want)
	}
	again := *h.QueueRun
	again.report, again.Dispatcher.Cooldown = QueueReport{}, &SiteCooldown{}
	if report, err := again.Run(t.Context()); err != nil || report.End != QueueWaits || len(h.started) != 2 {
		t.Errorf("second run: %+v, %v, started %v", report, err, h.started)
	}
}

func TestQueueRunEndsWhenEveryVideoWouldFail(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1", siteA+"2")
	h.answers[siteA+"1"] = []error{domain.ErrArchiveKeys}
	report := h.run(t.Context())
	if report.End != QueueHeld || report.Problem != "archive_keys" || report.Left.Videos != 2 || len(h.started) != 1 {
		t.Errorf("rejected keys: %+v, started %v", report, h.started)
	}

	refused := fmt.Errorf("%w: %w", errCreateRefused, domain.ErrArchiveAccess)
	h = newQueueRun(t, siteA+"1", siteA+"2")
	h.answers[siteA+"1"] = []error{refused}
	report = h.run(t.Context())
	if report.End != QueueRefused || report.Count(StatusBlocked) != 1 || report.Left.Videos != 1 || len(h.started) != 1 {
		t.Errorf("a collection that refuses: %+v, started %v", report, h.started)
	}

	// Once a video was archived there, the refusal is about the other video.
	h = newQueueRun(t, siteA+"1", siteA+"2", siteA+"3")
	h.answers[siteA+"2"] = []error{refused}
	if report = h.run(t.Context()); report.End != QueueFinished || report.Count(StatusDone) != 2 {
		t.Errorf("one refused video: %+v", report)
	}
}

// The channel of now could not be opened, so the list is not finished.
func TestQueueRunIsNotFinishedWhileLinksAreClosed(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteB+"1")
	until := h.clock.now().Add(2 * time.Hour)
	h.Closed = ClosedLinks{Count: 1, Until: until}
	report := h.run(t.Context())
	if report.End != QueueWaits || report.Count(StatusDone) != 1 || report.Left.Next.ErrorKind != "bot_check" || !report.Left.NextAt.Equal(until) {
		t.Errorf("report = %+v", report)
	}
}

// Nothing else uses the disk, so a second attempt would find no more room.
func TestQueueRunDoesNotTryAgainWithoutRoom(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1", siteA+"2")
	h.answers[siteA+"1"] = []error{fmt.Errorf("%w: need 9 bytes, 1 free", domain.ErrNeedsSpace)}
	report := h.run(t.Context())
	if report.End != QueueFinished || report.Count(StatusFailed) != 1 || report.Count(StatusDone) != 1 || !slices.Equal(h.started, []string{"1", "2"}) {
		t.Errorf("report = %+v, started %v", report, h.started)
	}
}

func TestQueueRunStops(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	h := newQueueRun(t, siteA+"1", siteA+"2")
	h.answers[siteA+"2"] = []error{context.Canceled}
	first := h.OnOutcome
	h.OnOutcome = func(o QueueOutcome) {
		first(o)
		cancel()
	}
	report := h.run(ctx)
	if report.End != QueueStopped || report.Count(StatusDone) != 1 || report.Left.Videos != 1 {
		t.Errorf("report = %+v", report)
	}
	if again := newQueueRun(t); again.run(ctx).End != QueueStopped {
		t.Error("a run that is stopped before it begins does not say so")
	}
}

// Nobody knows how long a stream runs, so it must not keep the command going.
func TestQueueRunLeavesStreamsAlone(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1")
	h.add(domain.Job{URL: siteB + "stream", Kind: domain.JobLive})
	report := h.run(t.Context())
	if report.End != QueueFinished || report.Left.Streams != 1 || report.Left.Videos != 0 || !slices.Equal(h.started, []string{"1"}) {
		t.Errorf("report = %+v, started %v", report, h.started)
	}
}

// A computer that vanished holds its video for the rest of the lease.
func TestQueueRunWaitsForAVanishedWorker(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1")
	if _, ok, err := h.store.Lease(t.Context(), "vanished", 2*time.Minute); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if report := h.run(t.Context()); report.End != QueueFinished || report.Count(StatusDone) != 1 {
		t.Errorf("report = %+v", report)
	}
	h.wantTold("waits 2m0s for 1", "1/1 uploads Title of 1", "1 is done done")
}

// brokenQueue fails as often as failures says.
type brokenQueue struct {
	QueueStore
	failures int
}

func (q *brokenQueue) Lease(ctx context.Context, owner string, ttl time.Duration, filter ...ports.LeaseFilter) (domain.Job, bool, error) {
	if q.failures > 0 {
		q.failures--
		return domain.Job{}, false, errors.New("disk I/O error")
	}
	return q.QueueStore.Lease(ctx, owner, ttl, filter...)
}

func TestQueueRunGivesUpWhenTheStoreStaysBroken(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1")
	h.Store = &brokenQueue{QueueStore: h.store, failures: maxStoreFailures - 1}
	if report := h.run(t.Context()); report.Count(StatusDone) != 1 {
		t.Errorf("report = %+v after a busy moment", report)
	}
	h = newQueueRun(t, siteA+"1")
	h.Store = &brokenQueue{QueueStore: h.store, failures: 100}
	if report, err := h.Run(t.Context()); err == nil || report.Left.Videos != 1 {
		t.Errorf("report = %+v, err = %v; want the error of the store", report, err)
	}
}

// A problem before the video, such as a missing yt-dlp, is tried like any other
// failure and does not vanish.
func TestQueueRunReportsARunnerThatCannotStart(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1")
	h.Dispatcher.RunnerFactory = func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
		return nil, errors.New("yt-dlp not found")
	}
	report := h.run(t.Context())
	if report.Count(StatusFailed) != 1 || !strings.Contains(report.Results[0].Err.Error(), "yt-dlp not found") {
		t.Errorf("report = %+v", report)
	}
}

func TestErrorKind(t *testing.T) {
	t.Parallel()
	if got := ErrorKind(fmt.Errorf("x: %w", domain.ErrBotCheck)); got != "bot_check" {
		t.Errorf("ErrorKind() = %q", got)
	}
}
