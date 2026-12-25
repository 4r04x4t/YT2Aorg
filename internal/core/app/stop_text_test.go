package app

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// explained is a dispatcher that notes in logs what it is asked to put into words.
func explained(d *Dispatcher, logs *bytes.Buffer) *Dispatcher {
	d.Owner, d.Logger = "worker", slog.New(slog.NewJSONHandler(logs, nil))
	d.Explain = func(job domain.Job, _ time.Time) StopText {
		return StopText{Cause: "cause " + job.ErrorKind, Action: "do " + string(job.State), Next: "next " + job.NotBefore.UTC().Format(time.TimeOnly)}
	}
	return d
}

// Every job that waits, stops or is left out says in the log why, what helps and when it
// goes on.
func TestTheLogExplainsEveryStop(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	later := clock.now().Add(3 * time.Hour)
	for name, tt := range map[string]struct {
		result  Result
		message string
		reason  string
		help    string
	}{
		"login rests":  {Result{Status: StatusBlocked, Err: &domain.SessionNeededError{Login: "mine", RestsUntil: later}}, "job state changed", "cause session_rests", "do queued"},
		"unreachable":  {Result{Status: StatusFailed, Err: domain.ErrSiteUnreachable}, "job state changed", "cause site_unreachable", "do queued"},
		"item busy":    {Result{Status: StatusFailed, Err: &ItemBusyError{}}, "job state changed", "cause item_busy", "do queued"},
		"login needed": {Result{Status: StatusBlocked, Err: &domain.SessionNeededError{}}, "job waits for a login", "cause session_login", "do needs_session"},
		"for members":  {Result{Status: StatusSkipped, Err: domain.ErrMembersOnly}, "job skipped", "cause members_only", "do skipped"},
		"blocked":      {Result{Status: StatusBlocked, Err: domain.ErrUnsupportedURL}, "job blocked", "cause unsupported_url", "do blocked"},
		"rate limit":   {Result{Status: StatusBlocked, Err: domain.ErrRateLimited}, "job state changed", "cause rate_limited", "do queued"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := openDispatchStore(t, clock.now)
			mustDispatchEnqueue(t, store, domain.Job{URL: link(1)})
			var logs bytes.Buffer
			d := explained(&Dispatcher{Store: store, Now: clock.now, RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
				tt.result.URL = url
				return Report{Results: []Result{tt.result}}, nil
			})}, &logs)
			mustDispatch(t, d)
			want := map[string]any{"msg": tt.message, "reason": tt.reason, "help": tt.help}
			lines := logLines(t, &logs)
			at := slices.IndexFunc(lines, func(line map[string]any) bool { return hasFields(line, want) })
			if at < 0 {
				t.Fatalf("no line with %v in\n%s", want, logs.String())
			}
			if next, _ := lines[at]["goes_on"].(string); next == "" {
				t.Errorf("nothing about the time in %v", lines[at])
			}
		})
	}
}

// A refusal by the spam check, also one of another command, keeps every job from
// starting. The log says so once, and once when it is over.
func TestTheLogNamesTheSpamHold(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	mustDispatchEnqueue(t, store, domain.Job{URL: link(1)})
	refusal := domain.Refusal{Identifier: "youtube-x", Spam: true, Message: "appears to be spam"}
	if err := store.RememberRefusal(t.Context(), refusal); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	ran := 0
	d := explained(&Dispatcher{Store: store, Now: clock.now, RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
		ran++
		return Report{Results: []Result{{URL: url, Status: StatusDone}}}, nil
	})}, &logs)
	look := func() {
		t.Helper()
		if _, err := d.DispatchNext(t.Context()); err != nil {
			t.Fatal(err)
		}
		clock.advance(spamLook)
	}
	look()
	look()
	lines := aboveInfo(logLines(t, &logs))
	want := map[string]any{"level": "ERROR", "problem": ArchiveSpamKind, "refused": "youtube-x", "reason": "cause archive_spam"}
	if len(lines) != 1 || !hasFields(lines[0], want) || ran != 0 {
		t.Fatalf("lines = %v, %d jobs ran", lines, ran)
	}
	if err := store.Retry(t.Context(), "youtube-x", clock.now()); err != nil {
		t.Fatal(err)
	}
	look()
	look()
	if ran != 1 || !strings.Contains(logs.String(), "the queue goes on") {
		t.Errorf("%d jobs ran, log:\n%s", ran, logs.String())
	}
}

// An upload may wait for a day in one run. The job says so, and forgets it with the next
// step.
func TestAWaitingUploadIsKnownToTheJob(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	id := mustDispatchEnqueue(t, store, domain.Job{URL: link(1)}).ID
	job, _, err := store.Lease(t.Context(), "worker", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	notifier := &recordingNotifier{}
	d := &Dispatcher{Store: store, Owner: "worker", Now: clock.now, Notifier: notifier}
	if err := d.recordProgress(t.Context(), &job, Event{Kind: EventArchiveBusy, Wait: 10 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	stored, err := store.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	until, waits := ArchiveWait(stored, clock.now())
	if !waits || !until.Equal(clock.now().Add(10*time.Minute)) || len(notifier.progress) != 1 {
		t.Errorf("waits %v until %v, told %v", waits, until, notifier.progress)
	}
	desk := &JobDesk{Intake: &Intake{Now: clock.now}}
	if problem := desk.Problem(LocalAdmin(), stored); problem == nil || problem.Key != ArchiveBusyKind || !problem.Continues {
		t.Errorf("problem = %+v", problem)
	}
	if _, waits := ArchiveWait(stored, until); waits {
		t.Error("the wait is over, and the job still waits")
	}
	if err := d.recordProgress(t.Context(), &job, Event{Kind: EventVerifying}); err != nil {
		t.Fatal(err)
	}
	if stored, err = store.Get(t.Context(), id); err != nil || !stored.Options.ArchiveBusyUntil.IsZero() {
		t.Errorf("busy until %v, %v", stored.Options.ArchiveBusyUntil, err)
	}
}

// busyArchive tells one wait before it takes an upload.
type busyArchive struct{ *fakeArchive }

func (a busyArchive) Upload(ctx context.Context, item domain.Item) error {
	ports.ReportArchiveWait(ctx, 7*time.Minute)
	return a.fakeArchive.Upload(ctx, item)
}

func TestTheArchiverPassesOnThatTheArchiveIsBusy(t *testing.T) {
	t.Parallel()
	e := newEnv()
	archiver := e.archiver(t)
	archiver.Store = busyArchive{e.archive}
	var waits []Event
	report, err := archiver.Archive(t.Context(), videoURL, Options{OnEvent: func(event Event) {
		if event.Kind == EventArchiveBusy {
			waits = append(waits, event)
		}
	}})
	if err != nil || report.Count(StatusDone) != 1 {
		t.Fatal(report, err)
	}
	if len(waits) != 1 || waits[0].Wait != 7*time.Minute || waits[0].Identifier != "youtube-aaaaaaaaaaa" {
		t.Errorf("waits = %+v", waits)
	}
}

// The message of a job in the chat must not stay at "Downloading" when the server stops.
func TestAStoppedServerTellsTheChat(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	mustDispatchEnqueue(t, store, domain.Job{URL: link(1), ChatID: 5, MessageID: 6})
	ctx, stop := context.WithCancel(t.Context())
	notifier := &recordingNotifier{}
	d := &Dispatcher{Store: store, Owner: "worker", Now: clock.now, Notifier: notifier,
		RunnerFactory: runnerFactory(func(ctx context.Context, url string) (Report, error) {
			stop()
			return Report{Results: []Result{{URL: url, Status: StatusFailed, Err: ctx.Err()}}}, ctx.Err()
		})}
	_, _ = d.DispatchNext(ctx)
	if len(notifier.progress) == 0 || notifier.progress[len(notifier.progress)-1] != domain.JobQueued {
		t.Errorf("told %v", notifier.progress)
	}
}

// The overview names what holds the queue, why jobs wait and why others stopped.
func TestTheOverviewNamesEveryReason(t *testing.T) {
	t.Parallel()
	intake, _, clock := testIntake(t)
	view := &ServerView{Jobs: &JobDesk{Store: (&RunningJobs{}).Store(intake.Store), Intake: intake}, Readiness: &Readiness{}, Now: clock.now}
	view.Readiness.Release()
	put := func(n int, kind string, blocked bool) domain.Job {
		t.Helper()
		mustDispatchEnqueue(t, intake.Store, domain.Job{URL: link(n), UserID: 1})
		job, ok, err := intake.Store.Lease(t.Context(), "w", time.Hour)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		job.ErrorKind = kind
		if blocked {
			job.State = domain.JobBlocked
			err = intake.Store.Complete(t.Context(), job)
		} else {
			err = intake.Store.Defer(t.Context(), job, clock.now().Add(time.Hour))
		}
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	put(1, "session_rests", false)
	put(2, "archive_busy", false)
	put(3, "bot_check", false) // the pause of its site has a notice of its own
	put(4, "unavailable", true)
	put(5, "needs_space", true)
	for _, actor := range []Actor{LocalAdmin(), testUser(t, 1, false)} {
		reasons := map[string][]string{}
		for _, notice := range overviewOf(t, view, actor).Notices {
			reasons[notice.Code] = append(reasons[notice.Code], notice.Reasons...)
			if notice.Code == NoticeWaiting && (notice.Count != 1 || !notice.Until.Equal(clock.now().Add(time.Hour))) {
				t.Errorf("notice = %+v", notice)
			}
		}
		slices.Sort(reasons[NoticeWaiting])
		slices.Sort(reasons[NoticeBlocked])
		wantEqual(t, "waiting", strings.Join(reasons[NoticeWaiting], " "), "archive_busy session_rests")
		wantEqual(t, "blocked", strings.Join(reasons[NoticeBlocked], " "), "space unavailable")
	}
	refused := put(6, ArchiveSpamKind, true)
	overview := overviewOf(t, view, LocalAdmin())
	wantEqual(t, "queue", overview.Server.Queue+" "+overview.Server.Hold, ServerHeld+" "+ArchiveSpamKind)
	wantEqual(t, "notice", overview.Notices[0].Code+" "+overview.Notices[0].Name, ArchiveSpamKind+" "+refused.ID)
	for _, notice := range overviewOf(t, view, testUser(t, 2, false)).Notices {
		if notice.Name != "" {
			t.Errorf("another user sees %+v", notice)
		}
	}
}

// A full disk is looked at every minute. The hold is explained once, not 1,440 times a day.
func TestTheLogExplainsAHoldOnce(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	mustDispatchEnqueue(t, store, domain.Job{URL: link(1)})
	var logs bytes.Buffer
	d := explained(&Dispatcher{Store: store, Now: clock.now, RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
		return Report{Results: []Result{{URL: url, Status: StatusBlocked, Err: domain.ErrDiskFull}}}, nil
	})}, &logs)
	for range 5 {
		mustDispatch(t, d)
		clock.advance(diskFullPause)
	}
	lines := logLines(t, &logs)
	var told []map[string]any
	for _, line := range lines {
		if line["reason"] != nil {
			told = append(told, line)
		}
	}
	want := map[string]any{"msg": "the video queue is on hold", "reason": "cause disk_full", "help": "do queued"}
	if len(told) != 1 || !hasFields(told[0], want) || told[0]["goes_on"] == nil {
		t.Errorf("%d lines explain the hold, want one with %v:\n%s", len(told), want, logs.String())
	}
}
