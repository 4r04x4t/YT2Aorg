package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type fakePicker struct {
	picked Picked
	err    error
}

func (p fakePicker) Pick(context.Context, []string, Options) (Picked, error) { return p.picked, p.err }

func picks(urls ...string) fakePicker {
	var p fakePicker
	for _, url := range urls {
		p.picked.Videos = append(p.picked.Videos, ports.Entry{URL: url})
	}
	return p
}

type fillHarness struct {
	t     *testing.T
	clock *testClock
	store ports.JobStore
}

func newFillHarness(t *testing.T) *fillHarness {
	clock := newTestClock()
	// Like a real clock, this one never shows the same time twice.
	return &fillHarness{t: t, clock: clock, store: openDispatchStore(t, func() time.Time {
		clock.advance(time.Microsecond)
		return clock.now()
	})}
}

// add queues a job and, unless state is queued, runs it into that state.
func (h *fillHarness) add(job domain.Job, state domain.JobState) domain.Job {
	h.t.Helper()
	h.clock.advance(time.Second)
	queued := mustDispatchEnqueue(h.t, h.store, job)
	if state == domain.JobQueued {
		return queued
	}
	h.clock.advance(time.Second)
	leased, ok, err := h.store.Lease(h.t.Context(), "worker", time.Minute)
	if err != nil || !ok || leased.ID != queued.ID {
		h.t.Fatalf("lease: %+v, %t, %v", leased, ok, err)
	}
	leased.State = state
	if state == domain.JobFailed {
		err = h.store.Fail(h.t.Context(), leased, time.Time{})
	} else {
		err = h.store.Complete(h.t.Context(), leased)
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return h.get(queued.ID)
}

func (h *fillHarness) get(id string) domain.Job {
	h.t.Helper()
	job, err := h.store.Get(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return job
}

// waiting returns the addresses of the queued jobs in the order they would run.
func (h *fillHarness) waiting() []string {
	h.t.Helper()
	h.clock.advance(time.Second)
	var urls []string
	for {
		job, ok, err := h.store.Lease(h.t.Context(), "reader", time.Hour)
		if err != nil {
			h.t.Fatal(err)
		}
		if !ok {
			return urls
		}
		urls = append(urls, job.URL)
	}
}

func fill(t *testing.T, f QueueFiller, opts Options) (Report, int) {
	t.Helper()
	filled, err := f.Fill(t.Context(), []string{"https://a.list.example/"}, opts)
	if err != nil {
		t.Fatal(err)
	}
	return filled.Report, filled.Queued
}

func TestFillQueuesTheVideosInOrder(t *testing.T) {
	t.Parallel()
	h := newFillHarness(t)
	picker := picks("https://youtu.be/aaaaaaaaaaa", "https://videos.example/watch/7")
	picker.picked.Report = Report{Results: []Result{{Status: StatusSkipped}}, Unseen: Unseen{Videos: 3}}
	report, queued := fill(t, QueueFiller{Store: h.store, Picker: picker}, Options{Collection: "mine", Limit: 2, DryRun: true})
	if queued != 2 || len(report.Results) != 1 || report.Unseen.Videos != 3 {
		t.Errorf("queued %d, report %+v", queued, report)
	}
	if got := h.waiting(); !slices.Equal(got, []string{videoURL, "https://videos.example/watch/7"}) {
		t.Errorf("queue = %v", got)
	}
}

// What a site deletes after some time runs first, the oldest before the others, as
// with `jobs add`.
func TestFillPutsVideosThatWillBeDeletedFirst(t *testing.T) {
	t.Parallel()
	h := newFillHarness(t)
	h.clock.advance(1000 * time.Hour)
	const newer, older = "https://www.twitch.tv/videos/2000000002", "https://www.twitch.tv/videos/2000000001"
	picker := fakePicker{picked: Picked{Videos: []ports.Entry{
		{URL: videoURL, Title: "stays"},
		{URL: newer, StartedAt: h.clock.now().Add(-24 * time.Hour), Expires: true},
		{URL: older, StartedAt: h.clock.now().Add(-72 * time.Hour), Expires: true},
	}}}
	fill(t, QueueFiller{Store: h.store, Picker: picker}, Options{Collection: "mine"})
	jobs, err := h.store.List(t.Context(), domain.JobFilter{Query: videoURL}, domain.JobPage{})
	if err != nil || len(jobs) != 1 || jobs[0].Options.Title != "stays" {
		t.Errorf("jobs = %+v, %v", jobs, err)
	}
	if got := h.waiting(); !slices.Equal(got, []string{older, newer, videoURL}) {
		t.Errorf("queue = %v", got)
	}
}

func TestFillReplacesOnlyWhatHasNotBegun(t *testing.T) {
	t.Parallel()
	h := newFillHarness(t)
	journal := &domain.UploadJournal{Identifier: "youtube-bbbbbbbbbbb", Files: []domain.SentFile{{Name: "b.info.json"}}}
	refused := h.add(domain.Job{URL: videoURL, Options: domain.JobOptions{Collection: "typo"}}, domain.JobBlocked)
	needsLogin := h.add(domain.Job{URL: "https://videos.example/login"}, domain.JobNeedsSession)
	// Every job that ran has a journal. An empty one says that it has sent nothing.
	tried := h.add(domain.Job{URL: "https://videos.example/tried", Options: domain.JobOptions{Upload: &domain.UploadJournal{}}}, domain.JobBlocked)
	old := h.add(domain.Job{URL: "https://videos.example/old"}, domain.JobQueued)
	begun := h.add(domain.Job{URL: video2URL, Options: domain.JobOptions{Upload: journal}}, domain.JobQueued)
	users := h.add(domain.Job{URL: "https://videos.example/user", UserID: 7}, domain.JobQueued)
	live := h.add(domain.Job{URL: "https://videos.example/live", Kind: domain.JobLive}, domain.JobQueued)
	h.clock.advance(time.Second)

	fill(t, QueueFiller{Store: h.store, Picker: picks(videoURL), Replace: true}, Options{Collection: "right"})
	for id, want := range map[string]domain.JobState{
		refused.ID: domain.JobCancelled, old.ID: domain.JobCancelled, needsLogin.ID: domain.JobCancelled, tried.ID: domain.JobCancelled,
		begun.ID: domain.JobQueued, users.ID: domain.JobQueued, live.ID: domain.JobQueued,
	} {
		if job := h.get(id); job.State != want {
			t.Errorf("%s is %s, want %s", job.URL, job.State, want)
		}
	}
	jobs, err := h.store.List(t.Context(), domain.JobFilter{States: []domain.JobState{domain.JobQueued}, Query: videoURL}, domain.JobPage{})
	if err != nil || len(jobs) != 1 || jobs[0].Options.Collection != "right" {
		t.Errorf("job of the corrected list = %+v, %v", jobs, err)
	}
}

func TestFillAddsToTheQueueByDefault(t *testing.T) {
	t.Parallel()
	h := newFillHarness(t)
	h.add(domain.Job{URL: "https://videos.example/old"}, domain.JobQueued)
	h.clock.advance(time.Second)
	fill(t, QueueFiller{Store: h.store, Picker: picks(videoURL)}, Options{})
	if got := h.waiting(); !slices.Equal(got, []string{"https://videos.example/old", videoURL}) {
		t.Errorf("queue = %v", got)
	}
}

// Only the job that began an upload can prove that the unfinished item is its
// own, so it goes on. A new job would stop at that item.
func TestFillContinuesAnInterruptedUpload(t *testing.T) {
	t.Parallel()
	journal := &domain.UploadJournal{Identifier: "youtube-aaaaaaaaaaa", Files: []domain.SentFile{{Name: "a.info.json"}}}
	for _, state := range []domain.JobState{domain.JobQueued, domain.JobBlocked, domain.JobNeedsSession, domain.JobFailed} {
		t.Run(string(state), func(t *testing.T) {
			t.Parallel()
			h := newFillHarness(t)
			begun := h.add(domain.Job{URL: videoURL, Options: domain.JobOptions{Upload: journal}}, state)
			h.clock.advance(time.Second)
			fill(t, QueueFiller{Store: h.store, Picker: picks(video2URL, videoURL), Replace: true}, Options{Collection: "mine"})
			if job := h.get(begun.ID); job.State != domain.JobQueued || job.Options.Upload == nil {
				t.Errorf("job = %+v, want it queued with its journal", job)
			}
			if got := h.waiting(); !slices.Equal(got, []string{videoURL, video2URL}) {
				t.Errorf("queue = %v, want the interrupted video first", got)
			}
		})
	}
}

// A video that is asked for again gets the settings of now, and it runs again
// although it was blocked. That matters most after a mistyped collection: the
// job has a record of a file then, but archive.org took nothing.
func TestFillAppliesTheSettingsOfNow(t *testing.T) {
	t.Parallel()
	refused := &domain.UploadJournal{Identifier: "youtube-aaaaaaaaaaa", Files: []domain.SentFile{{Name: "a.info.json"}}}
	accepted := refused.Accept()
	for name, tt := range map[string]struct {
		journal *domain.UploadJournal
		kind    string
		want    string
	}{
		"age":                       {kind: "age_restricted", want: "right"},
		"nothing was sent yet":      {journal: &domain.UploadJournal{}, kind: "unknown", want: "right"},
		"collection":                {journal: refused, kind: "archive_access", want: "right"},
		"keys":                      {journal: refused, kind: "archive_keys", want: "right"},
		"a file is there":           {journal: &accepted, kind: "archive_access", want: "typo"},
		"the answer was never seen": {journal: refused, kind: "unknown", want: "typo"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newFillHarness(t)
			h.add(domain.Job{URL: videoURL, Options: domain.JobOptions{Collection: "typo", Upload: tt.journal}, ErrorKind: tt.kind}, domain.JobBlocked)
			other := h.add(domain.Job{URL: video2URL}, domain.JobQueued)
			h.clock.advance(time.Second)
			fill(t, QueueFiller{Store: h.store, Picker: picks(videoURL)}, Options{Collection: "right"})
			jobs, err := h.store.List(t.Context(), domain.JobFilter{States: []domain.JobState{domain.JobQueued}, Query: videoURL}, domain.JobPage{})
			if err != nil || len(jobs) != 1 || jobs[0].Options.Collection != tt.want {
				t.Errorf("jobs = %+v, %v; want one for the collection %q", jobs, err, tt.want)
			}
			if job := h.get(other.ID); job.State != domain.JobQueued {
				t.Errorf("a video that was not asked for is %s", job.State)
			}
		})
	}
}

func TestFillReportsProblems(t *testing.T) {
	t.Parallel()
	h := newFillHarness(t)
	old := h.add(domain.Job{URL: "https://videos.example/old"}, domain.JobQueued)
	broken := errors.New("broken")
	if _, err := (QueueFiller{Store: h.store, Picker: fakePicker{err: broken}, Replace: true}).Fill(t.Context(), []string{videoURL}, Options{}); !errors.Is(err, broken) {
		t.Errorf("err = %v, want that of the lookup", err)
	}
	_, err := QueueFiller{Store: h.store, Picker: picks(videoURL, video2URL), Replace: true}.Fill(t.Context(), []string{videoURL}, Options{})
	if !errors.Is(err, ErrCollectionRequired) {
		t.Errorf("err = %v, want ErrCollectionRequired", err)
	}
	if job := h.get(old.ID); job.State != domain.JobQueued {
		t.Errorf("a list that could not be used replaced the queue: %+v", job)
	}
}

func TestFillReadsQueuesOfAnyLength(t *testing.T) {
	t.Parallel()
	h := newFillHarness(t)
	for i := range 230 {
		mustDispatchEnqueue(t, h.store, domain.Job{URL: "https://videos.example/" + time.Duration(i).String()})
	}
	fill(t, QueueFiller{Store: h.store, Picker: picks(videoURL), Replace: true}, Options{})
	if got := h.waiting(); !slices.Equal(got, []string{videoURL}) {
		t.Errorf("%d jobs wait, want only the new one", len(got))
	}
}

// A job whose video is on the disk goes on instead of a new one: Twitch may not have the
// video any more. The collection of now applies to it all the same.
func TestFillKeepsAJobWithItsDownload(t *testing.T) {
	q := newChoosyArchive(t, "wrong")
	refused, waits := q.add(t, "1", "wrong", ""), q.add(t, "2", "wrong", "")
	q.work(t)
	filler := QueueFiller{Store: q.Store, Downloaded: func() []string { return []string{refused.ID, waits.ID} }}
	options := domain.JobOptions{Collection: "right"}
	begun, err := filler.clear(t.Context(), []string{refused.URL, waits.URL}, ClosedLinks{})
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range []domain.Job{refused, waits} {
		if err := filler.enqueue(t.Context(), job.URL, ports.Entry{URL: job.URL}, begun, options); err != nil {
			t.Fatal(err)
		}
		if got := mustGetJob(t, q.Store, job.ID); got.State != domain.JobQueued || got.Options.Collection != "right" || got.ErrorKind != "" {
			t.Errorf("%s: %s in %q, %s", job.URL, got.State, got.Options.Collection, got.ErrorKind)
		}
	}
}

// A refused upload runs again only when its user says so: a list that names the
// video neither retries its job nor puts a new one in its place.
func TestFillLeavesARefusedUploadAlone(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{ArchiveSpamKind, ArchiveRefusedKind} {
		for _, replace := range []bool{false, true} {
			t.Run(fmt.Sprint(kind, replace), func(t *testing.T) {
				t.Parallel()
				h := newFillHarness(t)
				job := h.add(domain.Job{URL: videoURL}, domain.JobQueued)
				leased, _, err := h.store.Lease(t.Context(), "worker", time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				leased.State, leased.ErrorKind = domain.JobBlocked, kind
				leased.Identifier, leased.ErrorMessage = "youtube-refused", "no, says archive.org"
				if err := h.store.Complete(t.Context(), leased); err != nil {
					t.Fatal(err)
				}
				report, queued := fill(t, QueueFiller{Store: h.store, Picker: picks(videoURL), Replace: replace}, Options{Collection: "mine"})
				if queued != 0 || report.Count(StatusBlocked) != 1 {
					t.Errorf("queued %d, and nobody is told that the video does not run: %+v", queued, report)
				} else if told := report.Results[0]; ErrorKind(told.Err) != kind || told.Identifier != "youtube-refused" ||
					told.URL != videoURL || !strings.Contains(told.Err.Error(), "says archive.org") {
					t.Errorf("told %+v", told)
				}
				if stored := h.get(job.ID); stored.State != domain.JobBlocked {
					t.Errorf("job = %+v", stored)
				}
				if got := h.waiting(); len(got) != 0 {
					t.Errorf("queue = %v", got)
				}
			})
		}
	}
}
