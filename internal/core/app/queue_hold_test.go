package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestDispatcherNamesProblemsTheUserCanAct(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		err  error
		want string
	}{
		{domain.ErrArchiveAccess, "archive_access"},
		{domain.ErrArchiveKeys, "archive_keys"}, // is an ErrArchiveAccess too
		{domain.ErrIdentifierTaken, "identifier_taken"},
		{domain.ErrItemUncertain, "item_uncertain"},
		{domain.ErrRemoteFileDiffers, "remote_file_differs"},
		{ErrItemPending, "item_pending"},
		{domain.ErrCookiesFile, "cookies_file"},
		{domain.ErrPrivateLink, "private_link"}, // is an ErrUnsupportedURL too
		{domain.ErrOtherStreams, "other_streams"},
		{ErrLiveInterrupted, "live_interrupted"},
		{domain.ErrDiskFull, "disk_full"}, // is an ErrNeedsSpace too
		{domain.ErrPartialItem, "partial_item"},
	} {
		if got := jobErrorKind(fmt.Errorf("upload: %w", tt.err)); got != tt.want {
			t.Errorf("jobErrorKind(%v) = %q, want %q", tt.err, got, tt.want)
		}
	}
}

// messageNotifier records what the message of each job says.
type messageNotifier struct {
	recordingNotifier
	mu   sync.Mutex
	told []string
}

func (n *messageNotifier) Progress(_ context.Context, job *domain.Job) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	job.MessageID = 7
	n.told = append(n.told, strings.TrimSuffix(fmt.Sprintf("%s %s %s", job.URL, job.State, job.ErrorKind), " "))
	return nil
}

func (n *messageNotifier) take() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	told := n.told
	n.told = nil
	return told
}

// heldQueue is a queue whose runs end with *problem until that is nil.
type heldQueue struct {
	*Dispatcher
	clock    *testClock
	store    ports.JobStore
	notifier *messageNotifier
	logs     *bytes.Buffer
	problem  error
	ran      []string
}

func newHeldQueue(t *testing.T, problem error, urls ...string) *heldQueue {
	t.Helper()
	q := &heldQueue{clock: newTestClock(), notifier: &messageNotifier{}, logs: &bytes.Buffer{}, problem: problem}
	q.store = openDispatchStore(t, q.clock.now)
	for _, url := range urls {
		mustDispatchEnqueue(t, q.store, domain.Job{URL: url, ChatID: 5})
		q.clock.advance(time.Second)
	}
	q.Dispatcher = &Dispatcher{Store: q.store, Owner: "worker", MaxAttempts: 2, Now: q.clock.now, Hold: &QueueHold{},
		Notifier: q.notifier, Logger: slog.New(slog.NewTextHandler(q.logs, nil)), Kinds: []domain.JobKind{domain.JobVideo},
		RunnerFactory: q.runner}
	return q
}

func (q *heldQueue) runner(_ context.Context, _ domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
	return dispatchRunnerFunc(func(_ context.Context, urls []string, _ Options) (Report, error) {
		q.ran = append(q.ran, urls[0])
		onEvent(Event{Kind: EventChecking, URL: urls[0]})
		if q.problem != nil {
			return Report{Results: []Result{ResultFor(urls[0], q.problem)}}, nil
		}
		transferred(urls[0], onEvent)
		return doneReport(urls[0]), nil
	}), nil
}

// transferred reports a video that was downloaded and uploaded.
func transferred(url string, onEvent func(Event)) {
	for _, kind := range []EventKind{EventDownloading, EventUploading, EventVerifying} {
		onEvent(Event{Kind: kind, URL: url})
	}
}

// requireUntouched checks that every job is still queued with all its attempts
// and that only the one of url met the problem.
func (q *heldQueue) requireUntouched(t *testing.T, url, kind string) {
	t.Helper()
	jobs, err := q.store.List(t.Context(), domain.JobFilter{}, domain.JobPage{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.State != domain.JobQueued || job.Attempts != 0 || job.NotBefore.After(q.clock.now()) {
			t.Errorf("held job = %+v, want it queued without a used attempt", job)
		}
		if first := job.URL == url; (job.ErrorKind == kind) != first {
			t.Errorf("%s: error kind = %q", job.URL, job.ErrorKind)
		}
	}
}

// drain dispatches until nothing is runnable and returns the jobs that ran.
func (q *heldQueue) drain(t *testing.T) []string {
	t.Helper()
	q.ran = nil
	for range 20 {
		handled, err := q.DispatchNext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !handled {
			return q.ran
		}
	}
	t.Fatalf("the queue does not come to rest: %q", q.ran)
	return nil
}

// TestServerProblemHoldsTheQueue covers problems that every video meets: only
// one job may run into them, it must not use up its attempts, and once the
// problem is solved everything goes on without a retry by hand.
func TestServerProblemHoldsTheQueue(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		problem error
		kind    string
		pause   time.Duration
	}{
		{fmt.Errorf("upload: %w", domain.ErrArchiveKeys), "archive_keys", 15 * time.Minute},
		{fmt.Errorf("read metadata: %w", domain.ErrCookiesFile), "cookies_file", time.Minute},
		{domain.ErrDiskFull, "disk_full", time.Minute},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			t.Parallel()
			urls := []string{"https://a.example/1", "https://b.example/2", "https://c.example/3"}
			q := newHeldQueue(t, tt.problem, urls...)
			for round := range 4 {
				if ran := q.drain(t); !slices.Equal(ran, urls[:1]) {
					t.Fatalf("round %d ran %q, want only the first job", round, ran)
				}
				if ran := q.drain(t); len(ran) != 0 {
					t.Fatalf("round %d: %q ran during the pause", round, ran)
				}
				want := urls[0] + " queued " + tt.kind
				if told := q.notifier.take(); len(told) != 2 || told[1] != want {
					t.Fatalf("round %d told %q, want %q after the start", round, told, want)
				}
				q.clock.advance(tt.pause)
			}
			q.requireUntouched(t, urls[0], tt.kind)
			if n := strings.Count(q.logs.String(), "queue is on hold"); n != 1 {
				t.Errorf("the hold was logged %d times, want once:\n%s", n, q.logs)
			}
			q.problem = nil
			if ran := q.drain(t); !slices.Equal(ran, urls) {
				t.Errorf("after the repair %q ran, want all jobs in order", ran)
			}
			if !strings.Contains(q.logs.String(), "queue goes on") {
				t.Error("the end of the hold was not logged")
			}
		})
	}
}

// The hold ends at the first step that proves the repair. A cookies file is good
// once a video downloads; the other workers must not wait for its upload.
func TestHoldEndsAtTheFirstProof(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		problem error
		want    EventKind
	}{{domain.ErrCookiesFile, EventDownloading}, {domain.ErrDiskFull, EventDownloading}, {domain.ErrArchiveKeys, EventVerifying}} {
		q := newHeldQueue(t, tt.problem, "https://a.example/1")
		q.drain(t)
		q.clock.advance(archiveKeysPause)
		var ended []EventKind
		q.RunnerFactory = func(_ context.Context, _ domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(_ context.Context, urls []string, _ Options) (Report, error) {
				transferred(urls[0], func(event Event) {
					before := strings.Contains(q.logs.String(), "queue goes on")
					onEvent(event)
					if !before && strings.Contains(q.logs.String(), "queue goes on") {
						ended = append(ended, event.Kind)
					}
				})
				return doneReport(urls[0]), nil
			}), nil
		}
		mustDispatch(t, q.Dispatcher)
		if !slices.Equal(ended, []EventKind{tt.want}) {
			t.Errorf("%v: the hold ended at %v, want %s", tt.problem, ended, tt.want)
		}
	}
}

// One worker tries again after the pause; the others wait for its answer.
func TestServerProblemIsTriedByOneWorker(t *testing.T) {
	t.Parallel()

	q := newHeldQueue(t, domain.ErrArchiveKeys, "https://a.example/1", "https://b.example/2", "https://c.example/3")
	q.drain(t)
	q.clock.advance(archiveKeysPause)
	second := &Dispatcher{Store: q.store, Owner: "second", Now: q.clock.now, Hold: q.Hold, RunnerFactory: q.runner}
	inside := q.RunnerFactory
	q.RunnerFactory = func(ctx context.Context, job domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
		if handled, err := second.DispatchNext(ctx); handled || err != nil {
			t.Errorf("a second worker took a job while the first tries: handled=%t err=%v", handled, err)
		}
		return inside(ctx, job, onEvent)
	}
	mustDispatch(t, q.Dispatcher)
}

// A try that ends before it met the problem, or an empty queue, proves nothing:
// the next job tries at once instead of after another pause.
func TestServerProblemTryWithoutAnswer(t *testing.T) {
	t.Parallel()

	q := newHeldQueue(t, domain.ErrArchiveKeys, "https://a.example/1", "https://b.example/2")
	q.drain(t)
	q.clock.advance(archiveKeysPause)
	q.problem = domain.ErrAlreadyArchived
	if ran := q.drain(t); len(ran) != 2 {
		t.Fatalf("%q ran, want both jobs", ran)
	}
	q.problem = domain.ErrArchiveKeys
	late := "https://d.example/4"
	mustDispatchEnqueue(t, q.store, domain.Job{URL: late})
	if ran := q.drain(t); !slices.Equal(ran, []string{late}) {
		t.Fatalf("%q ran, want the new job at once", ran)
	}
	if ran := q.drain(t); len(ran) != 0 {
		t.Fatalf("%q ran although the problem is back", ran)
	}
}

// Streams do not wait: what is not recorded now is lost, and a recording can
// be uploaded later.
func TestServerProblemDoesNotStopStreams(t *testing.T) {
	t.Parallel()

	q := newHeldQueue(t, domain.ErrArchiveKeys, "https://a.example/1", "https://b.example/2")
	q.drain(t)
	stream := mustDispatchEnqueue(t, q.store, domain.Job{URL: "https://c.example/live", Kind: domain.JobLive})
	for _, kinds := range [][]domain.JobKind{{domain.JobLive}, nil, {domain.JobVideo, domain.JobLive}} {
		if err := q.store.Retry(t.Context(), stream.ID, time.Time{}); err != nil && !errors.Is(err, domain.ErrJobNotFound) {
			t.Fatal(err)
		}
		live := &Dispatcher{Store: q.store, Owner: "live", Now: q.clock.now, Hold: q.Hold, Kinds: kinds,
			RunnerFactory: func(_ context.Context, _ domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
				return dispatchRunnerFunc(func(_ context.Context, urls []string, _ Options) (Report, error) {
					transferred(urls[0], onEvent)
					return doneReport(urls[0]), nil
				}), nil
			}}
		mustDispatch(t, live)
		if job := mustGetJob(t, q.store, stream.ID); job.State != domain.JobDone {
			t.Fatalf("kinds %v: stream = %+v, want done", kinds, job)
		}
		if handled, err := live.DispatchNext(t.Context()); handled || err != nil {
			t.Fatalf("kinds %v took a video: handled=%t err=%v", kinds, handled, err)
		}
		if ran := q.drain(t); len(ran) != 0 {
			t.Fatalf("kinds %v: the stream let %q start although nothing is repaired", kinds, ran)
		}
	}
	// A stream that meets the problem itself waits like any other deferred job.
	if err := q.store.Retry(t.Context(), stream.ID, time.Time{}); err != nil {
		t.Fatal(err)
	}
	live := &Dispatcher{Store: q.store, Owner: "live", Now: q.clock.now, Hold: q.Hold,
		Kinds: []domain.JobKind{domain.JobLive}, RunnerFactory: q.runner}
	mustDispatch(t, live)
	job := mustGetJob(t, q.store, stream.ID)
	if job.State != domain.JobQueued || job.Attempts != 0 || !job.NotBefore.Equal(q.clock.now().Add(archiveKeysPause)) {
		t.Fatalf("stream = %+v, want it deferred", job)
	}
}

// The user of a stream that meets the problem is told once, however short the
// pause is.
func TestServerProblemIsToldForStreams(t *testing.T) {
	t.Parallel()

	for _, problem := range []error{domain.ErrArchiveKeys, domain.ErrCookiesFile} {
		q := newHeldQueue(t, problem)
		stream := mustDispatchEnqueue(t, q.store, domain.Job{URL: "https://c.example/live", Kind: domain.JobLive, ChatID: 5})
		live := &Dispatcher{Store: q.store, Owner: "live", Hold: q.Hold, Notifier: q.notifier,
			Kinds: []domain.JobKind{domain.JobLive}, RunnerFactory: q.runner,
			Now: func() time.Time { q.clock.advance(time.Millisecond); return q.clock.now() }}
		mustDispatch(t, live)
		told := q.notifier.take()
		if want := stream.URL + " queued " + jobErrorKind(problem); len(told) != 2 || told[1] != want {
			t.Errorf("told %q, want %q once after the start", told, want)
		}
	}
}

// A job that already waits for its stream meets the problem like any other one:
// its message must name the repair, not the stream, because only this job tells
// anybody about it.
func TestServerProblemReplacesAStreamWait(t *testing.T) {
	t.Parallel()

	url := "https://a.example/stream"
	for _, wait := range []error{ErrLiveNotFinished, &domain.StreamNotStartedError{}} {
		for _, problem := range []error{domain.ErrArchiveKeys, domain.ErrCookiesFile} {
			for _, kind := range []domain.JobKind{domain.JobVideo, domain.JobLive} {
				t.Run(fmt.Sprintf("%s/%s/%s", jobErrorKind(wait), jobErrorKind(problem), kind), func(t *testing.T) {
					t.Parallel()
					q := newHeldQueue(t, wait)
					q.Kinds = nil
					id := mustDispatchEnqueue(t, q.store, domain.Job{URL: url, ChatID: 5, Kind: kind}).ID
					mustDispatch(t, q.Dispatcher)
					q.clock.advance(time.Hour)
					q.problem = problem
					q.notifier.take()
					mustDispatch(t, q.Dispatcher)
					want := url + " queued " + jobErrorKind(problem)
					if told := q.notifier.take(); told[len(told)-1] != want {
						t.Errorf("told %q, want %q at the end", told, want)
					}
					if job := mustGetJob(t, q.store, id); job.ErrorKind != jobErrorKind(problem) || job.State != domain.JobQueued {
						t.Errorf("stored job = %+v, want it to name the problem", job)
					}
					// The server could not look at the stream meanwhile, so the
					// job does not give up because of that time.
					q.clock.advance(100 * time.Hour)
					q.problem = wait
					mustDispatch(t, q.Dispatcher)
					if job := mustGetJob(t, q.store, id); job.State != domain.JobQueued || job.ErrorKind != jobErrorKind(wait) {
						t.Errorf("job after the repair = %+v, want it to wait for the stream again", job)
					}
				})
			}
		}
	}
}

// refusedUploads is a queue whose archive accepts the keys when it is asked, but
// refuses them for the next uploads. Both jobs are videos of their own.
func refusedUploads(t *testing.T, uploads []error) (*heldQueue, *env) {
	t.Helper()
	e := newEnv()
	for _, infos := range []map[string]domain.Info{e.resolver.infos, e.downloader.infos} {
		for url, info := range infos {
			info.Availability = "public"
			infos[url] = info
		}
	}
	archiver := e.archiver(t)
	archiver.Store = &keyArchive{fakeArchive: e.archive, answers: []error{nil}, uploads: uploads}
	q := newHeldQueue(t, nil, videoURL, video2URL)
	q.RunnerFactory = func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }
	return q, e
}

// archive.org can accept the keys when it is asked and refuse them for every
// upload. A day of that must not download the same video again and again.
func TestKeysThatOnlyUploadsRejectHoldTheQueue(t *testing.T) {
	t.Parallel()

	q, e := refusedUploads(t, slices.Repeat([]error{fmt.Errorf("put: %w", domain.ErrArchiveKeys)}, 200))
	for range 96 {
		q.drain(t)
		q.clock.advance(archiveKeysPause)
	}
	q.requireUntouched(t, videoURL, "archive_keys")
	if got := e.downloader.downloaded; !slices.Equal(got, []string{videoURL, videoURL}) {
		t.Errorf("downloads = %q, want the first video, and once more in case the refusal was a mistake", got)
	}
	logs := q.logs.String()
	if held, on := strings.Count(logs, "queue is on hold"), strings.Count(logs, "queue goes on"); held != 1 || on != 0 {
		t.Errorf("the hold was logged %d times and its end %d times, want once and never:\n%s", held, on, logs)
	}
}

// One wrong refusal must not stop the server until somebody restarts it.
func TestQueueRecoversFromOneWrongRefusal(t *testing.T) {
	t.Parallel()

	q, e := refusedUploads(t, []error{domain.ErrArchiveKeys})
	for range 2 {
		q.drain(t)
		q.clock.advance(archiveKeysPause)
	}
	if n := len(e.archive.uploaded); n != 2 {
		t.Errorf("uploads = %d, want both videos after one pause", n)
	}
	if n := strings.Count(q.logs.String(), "queue goes on"); n != 1 {
		t.Errorf("the end of the hold was logged %d times, want once:\n%s", n, q.logs)
	}
}

// TestDispatcherTellsWhenAJobWaits covers jobs that go back to the queue: the
// message in the chat must not go on saying "Downloading".
func TestDispatcherTellsWhenAJobWaits(t *testing.T) {
	t.Parallel()

	url := "https://a.example/1"
	for _, tt := range []struct {
		name string
		err  error
		want string // the last thing that was told
	}{
		{"data cap", &dataCapRetryError{retryAt: newTestClock().now().Add(5 * time.Hour), message: "data cap reached"}, "queued data_cap"},
		{"stream", &domain.StreamNotStartedError{}, "queued stream_not_started"},
		{"bot check", domain.ErrBotCheck, "queued bot_check"},
		{"short retry", errors.New("network"), "leased"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			q := newHeldQueue(t, tt.err, url)
			mustDispatch(t, q.Dispatcher)
			told := q.notifier.take()
			if len(told) == 0 || told[len(told)-1] != url+" "+tt.want {
				t.Fatalf("told %q, want %q at the end", told, tt.want)
			}
		})
	}
	t.Run("no message yet", func(t *testing.T) {
		t.Parallel()
		q := newHeldQueue(t, nil, url)
		q.RunnerFactory = runnerFactory(func(_ context.Context, url string) (Report, error) {
			return Report{Results: []Result{ResultFor(url, domain.ErrBotCheck)}}, nil
		})
		mustDispatch(t, q.Dispatcher)
		if told := q.notifier.take(); len(told) != 0 {
			t.Fatalf("told %q although the ID of a new message cannot be stored", told)
		}
	})
}
