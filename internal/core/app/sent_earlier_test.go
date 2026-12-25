package app

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// byHandAndQueue is one computer where commands and a queue share a job list, beside an
// archive.org that accepts files and lists none of them.
type byHandAndQueue struct {
	t     *testing.T
	clock *testClock
	store *sqlstore.Store
	site  *probeIA
}

func newByHandAndQueue(t *testing.T) *byHandAndQueue {
	t.Helper()
	b := &byHandAndQueue{t: t, clock: newTestClock(), site: &probeIA{}}
	b.store = openDispatchStore(t, b.clock.now)
	b.lose(true)
	return b
}

// lose makes archive.org accept files without listing them.
func (b *byHandAndQueue) lose(on bool) {
	b.site.mu.Lock()
	defer b.site.mu.Unlock()
	b.site.refuse = nil
	if on {
		b.site.refuse = func(w http.ResponseWriter, _ string) bool { w.WriteHeader(http.StatusOK); return true }
	}
}

// archiver is that of a new process.
func (b *byHandAndQueue) archiver() *Archiver {
	b.t.Helper()
	e := newEnv()
	setInfo(e, func(info *domain.Info) { info.Availability = "public" })
	a := e.archiver(b.t)
	a.OnEvent, a.Now, a.Sent = nil, b.clock.now, b.store
	a.Store = probeClient(b.t, b.site, iarchive.DefaultRetryPolicy())
	return a
}

// command is one run of `yt2aorg archive`. sent is how many files it sent.
func (b *byHandAndQueue) command(opts Options) (res Result, sent int) {
	b.t.Helper()
	before := len(b.site.sent())
	report, err := b.archiver().ArchiveMany(b.t.Context(), []string{videoURL}, opts)
	if err != nil || len(report.Results) != 1 {
		b.t.Fatal(report, err)
	}
	return report.Results[0], len(b.site.sent()) - before
}

// job runs the job with this ID once.
func (b *byHandAndQueue) job(id string) (job domain.Job, sent int) {
	b.t.Helper()
	before := len(b.site.sent())
	d := &Dispatcher{Store: b.store, Owner: "worker", Now: b.clock.now,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return b.archiver(), nil }}
	job = mustGetJob(b.t, b.store, id)
	if wait := job.NotBefore.Sub(b.clock.now()); wait > 0 {
		b.clock.advance(wait + time.Second)
	}
	mustDispatch(b.t, d)
	return mustGetJob(b.t, b.store, id), len(b.site.sent()) - before
}

// jobUntilItEnds runs the job until it has ended.
func (b *byHandAndQueue) jobUntilItEnds(id string) (job domain.Job, sent int) {
	b.t.Helper()
	for range 100 {
		var more int
		job, more = b.job(id)
		sent += more
		if job.State != domain.JobQueued {
			return job, sent
		}
	}
	b.t.Fatalf("the job does not end: %+v", job)
	return job, sent
}

func (b *byHandAndQueue) wantHeld(when string, res Result, sent int, cause error, job string) {
	b.t.Helper()
	var earlier *SentEarlierError
	if res.Status != StatusBlocked || !errors.As(res.Err, &earlier) || cause != nil && !errors.Is(res.Err, cause) || earlier.Job != job || sent != 0 {
		b.t.Fatalf("%s: %s, %v, %d files sent; want it held back because of job %q", when, res.Status, res.Err, sent, job)
	}
}

// Whoever repeats `yt2aorg archive` before archive.org lists the upload does not send it
// again, however long that takes, until he says so.
func TestACommandRemembersWhatTheLastOneSent(t *testing.T) {
	t.Parallel()
	b := newByHandAndQueue(t)
	if res, sent := b.command(Options{}); res.Status != StatusFailed || sent != 2 {
		t.Fatalf("the first run: %s, %v, sent %d", res.Status, res.Err, sent)
	}
	for _, opts := range []Options{{}, {FillIncomplete: true}} {
		res, sent := b.command(opts)
		b.wantHeld("at once", res, sent, nil, "")
		if ErrorKind(res.Err) != uploadPendingKind {
			t.Errorf("kind = %s", ErrorKind(res.Err))
		}
	}
	b.clock.advance(listingGrace)
	res, sent := b.command(Options{})
	b.wantHeld("after a day", res, sent, domain.ErrUploadUnlisted, "")

	if err := b.store.Retry(t.Context(), res.Identifier, b.clock.now()); err != nil {
		t.Fatal(err)
	}
	b.lose(false)
	if res, sent := b.command(Options{}); res.Status != StatusDone || sent != 2 {
		t.Fatalf("after the owner's word: %s, %v, sent %d", res.Status, res.Err, sent)
	}
	if left, err := b.store.CommandUploads(t.Context()); err != nil || len(left) != 0 {
		t.Errorf("remembered after everything is listed: %+v, %v", left, err)
	}
}

// Once archive.org lists the upload, the same command finds the video archived.
func TestAHeldCommandGoesOnWhenTheFilesAreListed(t *testing.T) {
	t.Parallel()
	b := newByHandAndQueue(t)
	b.command(Options{})
	b.site.mu.Lock()
	b.site.files = map[string][]probeFile{testIdentifier(testInfo("aaaaaaaaaaa", videoURL)): {
		{"aaaaaaaaaaa.info.json", "9", "x"}, {"aaaaaaaaaaa.webm", "9", "y"}}}
	b.site.mu.Unlock()
	if res, sent := b.command(Options{}); !errors.Is(res.Err, domain.ErrAlreadyArchived) || sent != 0 {
		t.Fatalf("%s, %v, sent %d", res.Status, res.Err, sent)
	}
}

// A job for a video that a command has sent waits for it like for an upload of its own.
func TestAJobWaitsForWhatACommandSent(t *testing.T) {
	t.Parallel()
	b := newByHandAndQueue(t)
	b.command(Options{})
	id := mustDispatchEnqueue(t, b.store, domain.Job{URL: videoURL}).ID
	job, sent := b.job(id)
	if job.State != domain.JobQueued || job.ErrorKind != uploadPendingKind || job.Attempts != 0 || sent != 0 {
		t.Fatalf("job = %+v, sent %d", job, sent)
	}
	job, sent = b.jobUntilItEnds(id)
	requireKind(t, job, domain.JobBlocked, UploadUnlistedKind)
	if sent != 0 {
		t.Fatalf("sent %d files", sent)
	}
	b.lose(false)
	if err := b.store.Retry(t.Context(), id, b.clock.now()); err != nil {
		t.Fatal(err)
	}
	if job, sent := b.jobUntilItEnds(id); job.State != domain.JobDone || sent != 2 {
		t.Fatalf("after the retry: %s %q, sent %d", job.State, job.ErrorMessage, sent)
	}
}

// A command does not send what a job has sent, whatever became of the job. Its own retry
// is the way to send it again.
func TestACommandRespectsWhatAJobSent(t *testing.T) {
	t.Parallel()
	b := newByHandAndQueue(t)
	id := mustDispatchEnqueue(t, b.store, domain.Job{URL: videoURL}).ID
	if job, sent := b.job(id); job.State != domain.JobQueued || sent != 2 {
		t.Fatalf("job = %+v, sent %d", job, sent)
	}
	res, sent := b.command(Options{})
	var busy *ItemBusyError
	if res.Status != StatusSkipped || !errors.As(res.Err, &busy) || busy.Job != id || busy.SentAt.IsZero() || sent != 0 {
		t.Fatalf("beside a job that goes on: %s, %v, sent %d", res.Status, res.Err, sent)
	}
	job, _ := b.jobUntilItEnds(id)
	requireKind(t, job, domain.JobBlocked, UploadUnlistedKind)
	res, sent = b.command(Options{})
	b.wantHeld("a blocked job", res, sent, domain.ErrUploadUnlisted, id)
	if err := b.store.Cancel(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	res, sent = b.command(Options{})
	b.wantHeld("a cancelled job", res, sent, domain.ErrUploadUnlisted, id)

	// So does a new job for the link, until its owner retries it.
	again := mustDispatchEnqueue(t, b.store, domain.Job{URL: videoURL}).ID
	job, sent = b.jobUntilItEnds(again)
	requireKind(t, job, domain.JobBlocked, UploadUnlistedKind)
	if again == id || sent != 0 {
		t.Fatalf("a new job sent %d files", sent)
	}
	b.lose(false)
	if err := b.store.Retry(t.Context(), again, b.clock.now()); err != nil {
		t.Fatal(err)
	}
	if job, sent := b.jobUntilItEnds(again); job.State != domain.JobDone || sent != 2 {
		t.Fatalf("after the retry: %s %q, sent %d", job.State, job.ErrorMessage, sent)
	}
}

// A memory that cannot be read is no reason to send something twice.
func TestNothingIsSentWithoutTheMemory(t *testing.T) {
	t.Parallel()
	b := newByHandAndQueue(t)
	if err := b.store.Close(); err != nil {
		t.Fatal(err)
	}
	if res, sent := b.command(Options{}); res.Status != StatusFailed || sent != 0 {
		t.Errorf("%s, %v, sent %d", res.Status, res.Err, sent)
	}
}
