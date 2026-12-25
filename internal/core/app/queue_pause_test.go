package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	channelList = "https://www.youtube.com/@journeys/videos"
	otherList   = "https://videos.example/list"
)

// closedQueue is a queue whose site youtube.com asked for a bot check. It must be
// left alone for another 80 minutes.
type closedQueue struct {
	*fillHarness
	store *sqlstore.Store
	gate  LinkGate
	waits []time.Duration
}

func newClosedQueue(t *testing.T) *closedQueue {
	t.Helper()
	h := newFillHarness(t)
	q := &closedQueue{fillHarness: h, store: h.store.(*sqlstore.Store)}
	q.gate = LinkGate{
		Store: h.store, MaxWait: 35 * time.Minute, Now: h.clock.now, Wait: h.clock.wait,
		Jitter: func(time.Duration) time.Duration { return 0 },
		OnWait: func(until time.Time) { q.waits = append(q.waits, until.Sub(h.clock.now()).Round(time.Minute)) },
	}
	if err := q.store.PauseSite(t.Context(), "youtube.com", h.clock.now().Add(80*time.Minute)); err != nil {
		t.Fatal(err)
	}
	return q
}

// recordingPicker notes which links it was asked to open.
type recordingPicker struct {
	fakePicker
	opened []string
}

func (p *recordingPicker) Pick(ctx context.Context, urls []string, opts Options) (Picked, error) {
	p.opened = append(p.opened, urls...)
	return p.fakePicker.Pick(ctx, urls, opts)
}

// Looking up a channel is a request like any other. A link to a single video
// needs none, because its address has the ID.
func TestFillLeavesAPausedSiteAlone(t *testing.T) {
	t.Parallel()
	q := newClosedQueue(t)
	old := q.add(domain.Job{URL: video2URL, Options: domain.JobOptions{Collection: "before"}}, domain.JobQueued)
	elsewhere := q.add(domain.Job{URL: "https://videos.example/old"}, domain.JobQueued)
	picker := &recordingPicker{fakePicker: picks(videoURL)}
	filled, err := QueueFiller{Store: q.store, Picker: picker, Replace: true, Gate: q.gate}.
		Fill(t.Context(), []string{channelList, videoURL, otherList}, Options{Collection: "mine", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{videoURL, otherList}; !slices.Equal(picker.opened, want) || len(q.waits) != 0 {
		t.Errorf("opened %v after the waits %v, want %v", picker.opened, q.waits, want)
	}
	if filled.Closed.Count != 1 || filled.Queued != 1 || filled.Closed.Until.Sub(q.clock.now()).Round(time.Minute) != 80*time.Minute {
		t.Errorf("filled = %+v", filled)
	}
	// Nobody knows whether the channel still has the old video.
	if job := q.get(old.ID); job.State != domain.JobQueued {
		t.Errorf("a video of the closed channel is %s", job.State)
	}
	if job := q.get(elsewhere.ID); job.State != domain.JobCancelled {
		t.Errorf("a video that the list of now does not have is %s", job.State)
	}

	// Without a limit it is the same: its page is only read by its job, which waits.
	picker.opened = nil
	if _, err := (QueueFiller{Store: q.store, Picker: picker, Gate: q.gate}).Fill(t.Context(), []string{videoURL, channelList}, Options{}); err != nil ||
		!slices.Equal(picker.opened, []string{videoURL}) {
		t.Errorf("opened %v, %v", picker.opened, err)
	}
}

// The end of a pause that is near is waited for. Otherwise the videos of the
// channel would run with the settings of an earlier list.
func TestFillWaitsForTheEndOfAPause(t *testing.T) {
	t.Parallel()
	q := newClosedQueue(t)
	q.clock.advance(time.Hour)
	picker := &recordingPicker{fakePicker: picks(videoURL)}
	filled, err := QueueFiller{Store: q.store, Picker: picker, Gate: q.gate}.Fill(t.Context(), []string{channelList}, Options{Limit: 1})
	if err != nil || filled.Closed.Count != 0 || !slices.Equal(picker.opened, []string{channelList}) || !slices.Equal(q.waits, []time.Duration{20 * time.Minute}) {
		t.Errorf("filled = %+v, %v; opened %v after %v", filled, err, picker.opened, q.waits)
	}
	q = newClosedQueue(t)
	q.clock.advance(time.Hour)
	q.gate.Wait = func(context.Context, time.Duration) error { return context.Canceled }
	if _, err := (QueueFiller{Store: q.store, Picker: picker, Gate: q.gate}).Fill(t.Context(), []string{channelList}, Options{}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want the stop", err)
	}
}

// The bot check may come while the list is opened, before there is any job.
func TestFillNotesABotCheck(t *testing.T) {
	t.Parallel()
	q := newClosedQueue(t)
	const asked = "https://strict.example/channel"
	picker := fakePicker{picked: Picked{Report: Report{Results: []Result{
		ResultFor(asked, fmt.Errorf("resolve: %w", domain.ErrBotCheck)),
		*notAttempted(otherList, domain.ErrBotCheck), *notAttempted("https://strict.example/2", domain.ErrBotCheck),
		ResultFor("https://videos.example/gone", domain.ErrUnavailable),
	}}}}
	filled, err := QueueFiller{Store: q.store, Picker: picker, Gate: q.gate}.Fill(t.Context(), []string{asked}, Options{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(filled.Report.Results) != 2 || filled.Closed.Count != 2 {
		t.Errorf("filled = %+v; want the bot check itself, the video that is gone, and two links that were not looked at", filled)
	}
	until, _, err := q.store.PausedUntil(t.Context(), "strict.example")
	if err != nil || until.Sub(q.clock.now()).Round(time.Minute) != time.Hour || !until.Equal(filled.Closed.Until) {
		t.Errorf("the site is left alone until %s, %v", until, err)
	}
	if _, paused, err := q.store.PausedUntil(t.Context(), "videos.example"); paused || err != nil {
		t.Errorf("a site that nobody asked is left alone too: %v", err)
	}
}

func newPlanner(q *closedQueue, archiver ArchiveJobRunner) QueuePlanner {
	return QueuePlanner{Store: q.store, Archiver: archiver, Gate: q.gate}
}

func TestPlanLeavesAPausedSiteAlone(t *testing.T) {
	t.Parallel()
	q := newClosedQueue(t)
	q.clock.advance(time.Hour) // a plan does not wait, however near the end is
	var opened []string
	plan, err := newPlanner(q, dispatchRunnerFunc(func(_ context.Context, urls []string, opts Options) (Report, error) {
		opened = append(opened, urls...)
		if !opts.DryRun {
			t.Error("a plan would archive something")
		}
		return Report{Results: []Result{{URL: urls[0], Status: StatusPlanned}}}, nil
	})).Plan(t.Context(), []string{videoURL, otherList, channelList}, Options{Limit: 5})
	if err != nil || !slices.Equal(opened, []string{otherList}) || plan.Closed.Count != 2 || plan.Count(StatusPlanned) != 1 || len(q.waits) != 0 {
		t.Errorf("plan = %+v, %v; opened %v", plan, err, opened)
	}
	if left := plan.Closed.Until.Sub(q.clock.now()).Round(time.Minute); left != 20*time.Minute {
		t.Errorf("the pause has %s left", left)
	}
	// Nothing but closed links: the archiver is not asked at all.
	opened = nil
	if plan, err := newPlanner(q, nil).Plan(t.Context(), []string{videoURL}, Options{}); err != nil || plan.Closed.Count != 1 {
		t.Errorf("plan = %+v, %v", plan, err)
	}
}

// A bot check during a plan begins a pause, and the next plan keeps to it.
func TestPlanNotesABotCheck(t *testing.T) {
	t.Parallel()
	q := newClosedQueue(t)
	q.clock.advance(2 * time.Hour)
	requests := 0
	planner := newPlanner(q, dispatchRunnerFunc(func(_ context.Context, urls []string, _ Options) (Report, error) {
		requests++
		return Report{Results: []Result{{URL: urls[0], Status: StatusPlanned}, ResultFor(urls[1], domain.ErrBotCheck)}}, nil
	}))
	for range 3 {
		plan, err := planner.Plan(t.Context(), []string{videoURL, video2URL}, Options{Limit: 5})
		if err != nil || plan.Closed.Until.IsZero() {
			t.Fatalf("plan = %+v, %v", plan, err)
		}
	}
	if requests != 1 {
		t.Errorf("the site was asked in %d of three plans", requests)
	}
}

// In a plan the item of an upload that was cut off looks like that of somebody
// else. The queue knows better.
func TestPlanFindsUploadsThatWillBeFinished(t *testing.T) {
	t.Parallel()
	q := newClosedQueue(t)
	q.clock.advance(2 * time.Hour)
	begun := func(id string) domain.JobOptions {
		return domain.JobOptions{Upload: &domain.UploadJournal{Identifier: id, Files: []domain.SentFile{{Name: "x"}}}}
	}
	q.add(domain.Job{URL: videoURL, Options: begun("youtube-a")}, domain.JobFailed)
	q.add(domain.Job{URL: video2URL, Options: begun("youtube-b")}, domain.JobBlocked)
	q.add(domain.Job{URL: "https://videos.example/failed", Options: begun("site-failed")}, domain.JobFailed)
	q.add(domain.Job{URL: "https://videos.example/other-list", Options: begun("site-other")}, domain.JobQueued)
	incomplete := func(url, id string) Result {
		return Result{URL: url, Identifier: id, Title: "Title of " + id, Status: StatusBlocked, Err: domain.ErrIncompleteItem}
	}
	plan, err := newPlanner(q, dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
		return Report{Results: []Result{incomplete(videoURL, "youtube-a"), incomplete(video2URL, "youtube-b"), incomplete(otherList, "site-foreign")}}, nil
	})).Plan(t.Context(), []string{videoURL, video2URL, otherList}, Options{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range plan.Results {
		got = append(got, fmt.Sprintf("%s %s %s", r.Identifier, r.Status, r.Title))
	}
	want := []string{
		"youtube-a unfinished Title of youtube-a", "youtube-b blocked Title of youtube-b",
		"site-foreign blocked Title of site-foreign", "site-other unfinished ",
	}
	if !slices.Equal(got, want) || plan.Results[0].ItemURL != "https://archive.org/details/youtube-a" || plan.Results[0].Err != nil {
		t.Errorf("results = %q\nwant      %q", got, want)
	}
}

func TestPlanReportsProblems(t *testing.T) {
	t.Parallel()
	q := newClosedQueue(t)
	broken := errors.New("broken")
	failing := dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) { return Report{}, broken })
	if _, err := newPlanner(q, failing).Plan(t.Context(), []string{otherList}, Options{}); !errors.Is(err, broken) {
		t.Errorf("err = %v", err)
	}
	if err := q.store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := newPlanner(q, nil).Plan(t.Context(), []string{otherList}, Options{}); err == nil {
		t.Error("a queue that cannot be read gives no error")
	}
}

// Stores without pauses, such as those of other tests, close nothing.
func TestGateWithoutAStoreForPauses(t *testing.T) {
	t.Parallel()
	urls, closed, err := (LinkGate{}).open(t.Context(), []string{channelList}, nil)
	if err != nil || len(urls) != 1 || closed.Count != 0 {
		t.Errorf("open() = %v, %+v, %v", urls, closed, err)
	}
	report := Report{Results: []Result{ResultFor(channelList, domain.ErrBotCheck)}}
	if err := (LinkGate{}).note(t.Context(), &report, &closed); err != nil || closed.Until.IsZero() {
		t.Errorf("note() = %v, %+v", err, closed)
	}
}

var _ ports.JobStore = (*sqlstore.Store)(nil)
