package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// outage is a queue with one job and an archive.org whose look-ups answer with a bare
// 503, which says neither "too many requests" nor anything about the video.
type outage struct {
	t     *testing.T
	clock *testClock
	site  *probeIA
	store *sqlstore.Store
	d     *Dispatcher
	id    string
}

func newOutage(t *testing.T) *outage {
	t.Helper()
	o := &outage{t: t, clock: newTestClock(), site: &probeIA{down: true}}
	o.store = openDispatchStore(t, o.clock.now)
	e := newEnv()
	setInfo(e, func(info *domain.Info) { info.Availability = "public" })
	archiver := e.archiver(t)
	archiver.Store = probeClient(t, o.site, iarchive.DefaultRetryPolicy())
	o.d = &Dispatcher{Store: o.store, Owner: "worker", Now: o.clock.now, MaxAttempts: 3,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}
	o.id = mustDispatchEnqueue(t, o.store, domain.Job{URL: videoURL}).ID
	return o
}

func (o *outage) job() domain.Job { o.t.Helper(); return mustGetJob(o.t, o.store, o.id) }

// runFor runs the job whenever it is due, until it ends or that much time has passed. It
// returns the number of runs.
func (o *outage) runFor(limit time.Duration) (runs int) {
	o.t.Helper()
	end := o.clock.now().Add(limit)
	for ; o.job().State == domain.JobQueued; runs++ {
		if due := o.job().NotBefore.Add(time.Second); due.After(o.clock.now()) {
			o.clock.advance(due.Sub(o.clock.now()))
		}
		if !o.clock.now().Before(end) {
			return runs
		}
		mustDispatch(o.t, o.d)
	}
	return runs
}

// While archive.org does not answer look-ups, nothing is wrong with the job: it waits,
// says so, and uses up no attempt.
func TestAnOutageOfLookUpsUsesUpNoAttempt(t *testing.T) {
	t.Parallel()
	o := newOutage(t)
	runs := o.runFor(20 * time.Hour)
	if job := o.job(); job.State != domain.JobQueued || job.ErrorKind != "archive_down" || job.Attempts != 0 ||
		!strings.Contains(job.ErrorMessage, "503") {
		t.Fatalf("job = %s %q %q, %d attempts", job.State, job.ErrorKind, job.ErrorMessage, job.Attempts)
	}
	if runs < 10 || runs > 40 {
		t.Errorf("%d runs in 20 hours", runs)
	}
	o.site.setDown(false)
	o.runFor(3 * time.Hour)
	if job := o.job(); job.State != domain.JobDone {
		t.Errorf("after the outage: %s %q", job.State, job.ErrorMessage)
	}
}

// It does not wait for ever. After a day the outage counts like any other failure, and the
// job ends where its owner sees it. The owner's retry begins a new day.
func TestAnOutageOfLookUpsEnds(t *testing.T) {
	t.Parallel()
	o := newOutage(t)
	started := o.clock.now()
	for range 2 {
		o.runFor(1000 * time.Hour)
		job := o.job()
		requireKind(t, job, domain.JobFailed, "archive_down")
		if lasted := o.clock.now().Sub(started); lasted < 24*time.Hour || lasted > 30*time.Hour || job.Attempts != 3 {
			t.Fatalf("given up after %s and %d attempts", lasted, job.Attempts)
		}
		started = o.clock.now()
		if err := o.store.Retry(t.Context(), o.id, o.clock.now()); err != nil {
			t.Fatal(err)
		}
	}
}

// Two short outages are not one long one.
func TestAnAnswerEndsTheOutage(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	var cause error
	d := &Dispatcher{Store: store, Owner: "worker", Now: clock.now, MaxAttempts: 9,
		RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) { return failedReport(url, cause), nil })}
	id := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL}).ID
	run := func(err error) domain.Job {
		cause = err
		mustDispatch(t, d)
		return mustGetJob(t, store, id)
	}
	run(domain.ErrArchiveDown)
	clock.advance(23 * time.Hour)
	if job := run(domain.ErrSiteUnreachable); job.Attempts != 1 {
		t.Fatalf("attempts = %d", job.Attempts)
	}
	clock.advance(12 * time.Hour)
	if job := run(domain.ErrArchiveDown); job.State != domain.JobQueued || job.Attempts != 1 {
		t.Errorf("the second outage: %s, %d attempts", job.State, job.Attempts)
	}
}
