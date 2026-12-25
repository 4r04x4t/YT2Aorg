package app

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// quickSubscription collects without waiting long.
func quickSubscription(hub *ProgressHub) *HubSubscription {
	subscription := hub.Subscribe()
	subscription.Collect, subscription.ProgressEvery = time.Millisecond, time.Millisecond
	return subscription
}

func runWith(t *testing.T, hub *ProgressHub, id string, run func(ctx context.Context, onEvent func(Event))) {
	t.Helper()
	runner, err := hub.Runner(func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
		return dispatchRunnerFunc(func(ctx context.Context, _ []string, options Options) (Report, error) {
			run(ctx, options.OnEvent)
			return Report{}, nil
		}), nil
	})(t.Context(), domain.Job{ID: id}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.ArchiveMany(t.Context(), nil, Options{OnEvent: func(Event) {}}); err != nil {
		t.Fatal(err)
	}
}

func TestProgressIsReportedOncePerSecond(t *testing.T) {
	t.Parallel()

	hub := &ProgressHub{}
	subscription := hub.Subscribe()
	defer subscription.Close()
	subscription.Collect, subscription.ProgressEvery = time.Millisecond, 100*time.Millisecond
	var times []time.Time
	var last int64
	read := make(chan struct{})
	go func() {
		defer close(read)
		for last != 500 {
			update, err := subscription.Next(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			if progress, ok := update.Progress["job"]; ok {
				// When it was handed out, not when a busy computer woke this reader up.
				times, last = append(times, subscription.lastProgress), progress.Done
			}
		}
	}()
	runWith(t, hub, "job", func(ctx context.Context, _ func(Event)) {
		for n := range int64(500) {
			ports.ReportProgress(ctx, ports.TransferProgress{Step: ports.StepDownload, Done: n + 1})
			time.Sleep(time.Millisecond)
		}
	})
	<-read // the last value always arrives
	for at := 1; at < len(times); at++ {
		if gap := times[at].Sub(times[at-1]); gap < subscription.ProgressEvery {
			t.Errorf("two reports within %s", gap)
		}
	}
	if len(times) < 2 {
		t.Errorf("%d reports", len(times))
	}
}

func TestSlowSubscriberBlocksNobody(t *testing.T) {
	t.Parallel()

	hub := &ProgressHub{}
	slow, quick := hub.Subscribe(), quickSubscription(hub)
	defer slow.Close()
	defer quick.Close()
	for n := range 1000 {
		hub.Changed(fmt.Sprintf("job-%d", n%10))
	}
	hub.PreviewChanged("p")
	hub.ChannelRequestChanged("c")
	hub.Refresh(TopicChannels)
	hub.ServerChanged()
	for _, subscription := range []*HubSubscription{quick, slow} {
		update, err := subscription.Next(t.Context())
		if err != nil || len(update.Jobs) != 10 || !update.Previews["p"] || !update.ChannelRequests["c"] ||
			!update.Topics[TopicChannels] || !update.Server {
			t.Errorf("update = %+v %v", update, err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if update, err := quick.Next(ctx); err == nil {
		t.Errorf("an update without a change: %+v", update)
	}
}

func TestProgressBelongsToARun(t *testing.T) {
	t.Parallel()

	hub := &ProgressHub{}
	var late context.Context
	runWith(t, hub, "job", func(ctx context.Context, onEvent func(Event)) {
		late = ctx
		onEvent(Event{Kind: EventDownloading, Title: " A\x00title\u202e "})
		ports.ReportProgress(ctx, ports.TransferProgress{Step: ports.StepDownload, Done: 5})
		if got := hub.Progress("job"); got == nil || got.Done != 5 || got.UpdatedAt.IsZero() {
			t.Errorf("progress = %+v", got)
		}
		onEvent(Event{Kind: EventUploading})
		if got := hub.Progress("job"); got != nil {
			t.Errorf("progress of the last step = %+v", got)
		}
		ports.ReportProgress(ctx, ports.TransferProgress{Step: ports.StepUpload, Done: 1})
	})
	ports.ReportProgress(late, ports.TransferProgress{Done: 9})
	ports.ReportProgress(t.Context(), ports.TransferProgress{Done: 9}) // nobody listens
	if hub.Progress("job") != nil || len(hub.running) != 0 {
		t.Error("something is left after the run")
	}
	if title := hub.Title("job"); title != "A title" {
		t.Errorf("title = %q", title)
	}
	hub.Forget("job")
	if hub.Title("job") != "" || len(hub.titles) != 0 {
		t.Error("the title is left")
	}
	for n := range maxTitles + 10 {
		runWith(t, hub, fmt.Sprint(n), func(_ context.Context, onEvent func(Event)) { onEvent(Event{Title: "t"}) })
	}
	if len(hub.titles) > maxTitles {
		t.Errorf("%d titles are kept", len(hub.titles))
	}
}

func TestUploadSpeedIsMeasured(t *testing.T) {
	t.Parallel()

	clock := &accessClock{}
	hub := &ProgressHub{Now: clock.now}
	runWith(t, hub, "job", func(ctx context.Context, _ func(Event)) {
		report := func(file string, done int64) *JobProgress {
			clock.advance(time.Second)
			ports.ReportProgress(ctx, ports.TransferProgress{Step: ports.StepUpload, File: file, Done: done, Total: 1000})
			return hub.Progress("job")
		}
		if got := report("a", 0); got.BytesPerSecond != 0 || got.Left != 0 {
			t.Errorf("first = %+v", got)
		}
		for n := range int64(20) {
			report("a", 10*(n+1))
		}
		if got := report("a", 210); got.BytesPerSecond != 10 || got.Left != 79*time.Second {
			t.Errorf("speed = %v, left %v", got.BytesPerSecond, got.Left)
		}
		if got := report("b", 5); got.BytesPerSecond != 0 {
			t.Errorf("another file goes on with the old speed: %v", got.BytesPerSecond)
		}
		if got := report("b", 0); got.BytesPerSecond != 0 {
			t.Errorf("a new attempt goes on with the old speed: %v", got.BytesPerSecond)
		}
		if run := hub.running["job"]; len(run.samples) > 100 {
			t.Errorf("%d samples", len(run.samples))
		}
	})
}

func TestHubLeavesNoGoroutine(t *testing.T) {
	before := runtime.NumGoroutine()
	hub := &ProgressHub{}
	var group sync.WaitGroup
	ctx, cancel := context.WithCancel(t.Context())
	for range 50 {
		group.Go(func() {
			subscription := quickSubscription(hub)
			defer subscription.Close()
			for {
				if _, err := subscription.Next(ctx); err != nil {
					return
				}
			}
		})
	}
	for range 100 {
		hub.Changed("x")
	}
	cancel()
	group.Wait()
	waitFor(t, "the goroutines", func() bool { return runtime.NumGoroutine() <= before })
	if len(hub.subscribers) != 0 {
		t.Errorf("%d subscribers are left", len(hub.subscribers))
	}
}

// TestHubFollowsARealRun uses the real dispatcher and archiver, because they
// hand the event function over in two different ways.
func TestHubFollowsARealRun(t *testing.T) {
	t.Parallel()

	hub, store := &ProgressHub{}, openDispatchStore(t, time.Now)
	e := newEnv()
	public := e.resolver.infos[videoURL]
	public.Availability = "public"
	e.resolver.infos[videoURL], e.downloader.infos[videoURL] = public, public
	var steps []string
	archiver := e.archiver(t)
	archiver.OnEvent = nil
	archiver.Downloader = reportingDownloader{Downloader: e.downloader, seen: func() {
		if progress := hub.Progress(firstJob(t, store).ID); progress != nil {
			steps = append(steps, progress.Step)
		}
	}}
	job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, Options: domain.JobOptions{Collection: "c"}})
	var titles []string
	dispatcher := &Dispatcher{
		Store: store, Owner: "worker",
		RunnerFactory: hub.Runner(func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }),
		Notifier: checkingCompletionNotifier{onComplete: func(_ context.Context, job *domain.Job) error {
			titles = append(titles, hub.Title(job.ID))
			return nil
		}},
	}
	if handled, err := dispatcher.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("dispatch: %v %v", handled, err)
	}
	if stored, err := store.Get(t.Context(), job.ID); err != nil || stored.State != domain.JobDone {
		t.Fatalf("job = %+v %v", stored, err)
	}
	if !slices.Equal(steps, []string{ports.StepDownload}) || len(titles) != 1 || titles[0] == "" {
		t.Errorf("steps %v, titles %q", steps, titles)
	}

	// A stream gets the event function only from the factory.
	live := &LiveArchiver{Job: domain.Job{ID: "live", URL: videoURL}}
	runner, err := hub.Runner(func(_ context.Context, _ domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
		live.OnEvent = onEvent
		return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
			live.emit(EventDownloading, Result{Title: "Live title"})
			return Report{}, nil
		}), nil
	})(t.Context(), live.Job, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.ArchiveMany(t.Context(), nil, Options{}); err != nil || hub.Title("live") != "Live title" {
		t.Errorf("title of the stream = %q, %v", hub.Title("live"), err)
	}

	failing := hub.Runner(func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return nil, errors.New("no") })
	if runner, err := failing(t.Context(), job, nil); err == nil || runner != nil {
		t.Errorf("a factory that fails: %v %v", runner, err)
	}
}

func firstJob(t *testing.T, store ports.JobStore) domain.Job {
	t.Helper()
	jobs, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{Limit: 1})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs = %v %v", jobs, err)
	}
	return jobs[0]
}

type reportingDownloader struct {
	ports.Downloader
	seen func()
}

func (d reportingDownloader) Download(ctx context.Context, url, dir string, options domain.FetchOptions) (ports.Download, error) {
	ports.ReportProgress(ctx, ports.TransferProgress{Step: ports.StepDownload, Done: 1, Total: 2})
	d.seen()
	return d.Downloader.Download(ctx, url, dir, options)
}

// vault is a KeyVault in memory.
type vault struct {
	place             ports.KeyPlace
	checkErr, saveErr error
	reloaded          bool
	calls             []string
}

func (v *vault) Place() ports.KeyPlace { return v.place }

func (v *vault) Check(context.Context, string, string) error {
	v.calls = append(v.calls, "check")
	return v.checkErr
}

func (v *vault) Save(ctx context.Context, _, _ string) (string, error) {
	v.calls = append(v.calls, "save")
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if v.saveErr == nil {
		v.place.Present = true
	}
	return "/keys", v.saveErr
}

func (v *vault) Reload(context.Context) (bool, error) {
	v.calls = append(v.calls, "reload")
	return v.reloaded, nil
}

type hold struct {
	state  string
	lifted int
}

func (h *hold) Lift()         { h.state = ""; h.lifted++ }
func (h *hold) State() string { return h.state }

const deskAccess, deskSecret = "MARKERaccess", "MARKERsecret"

func TestKeysDeskSavesAndUsesKeys(t *testing.T) {
	t.Parallel()

	keys, held := &vault{}, &hold{state: ProblemArchiveKeys}
	desk := &KeysDesk{Vault: keys, Hold: held, OnChange: func(context.Context) { keys.calls = append(keys.calls, "apply") }}
	for _, actor := range []Actor{{}, testUser(t, 1, false)} {
		if second(desk.State(t.Context(), actor)) == nil || second(desk.Set(t.Context(), actor, deskAccess, deskSecret)) == nil {
			t.Errorf("user %d may see or set the keys", actor.UserID())
		}
	}
	state, err := desk.State(t.Context(), LocalAdmin())
	wantErr(t, "without keys", err, nil)
	wantEqual(t, "without keys", state.State, KeysMissing)
	// The browser may go away while archive.org is asked.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	state, err = desk.Set(gone, LocalAdmin(), deskAccess+"\n", " "+deskSecret)
	wantErr(t, "set", err, nil)
	wantEqual(t, "set", state.State, KeysAccepted)
	wantEqual(t, "lifted holds", held.lifted, 1)
	wantEqual(t, "order", strings.Join(keys.calls, " "), "check save apply")
	held.state = ProblemArchiveKeys
	wantEqual(t, "during a hold", desk.state().State, KeysRejected)
	keys.checkErr = errors.New("timeout")
	state, err = desk.Set(t.Context(), LocalAdmin(), deskAccess, deskSecret)
	wantErr(t, "outage", err, nil)
	wantEqual(t, "outage", state.State, KeysUnknown)
}

func TestKeysDeskRefusesKeys(t *testing.T) {
	t.Parallel()

	keys := &vault{}
	desk := &KeysDesk{Vault: keys}
	set := func(access, secret string) error {
		err := second(desk.Set(t.Context(), LocalAdmin(), access, secret))
		if err != nil && (strings.Contains(err.Error(), "MARKER") || strings.Contains(err.Error(), "break")) {
			t.Errorf("the error contains a key: %v", err)
		}
		return err
	}
	keys.checkErr = fmt.Errorf("no: %w", domain.ErrArchiveKeys)
	wantErr(t, "rejected", set(deskAccess, deskSecret), domain.ErrArchiveKeys)
	wantEqual(t, "calls for rejected keys", strings.Join(keys.calls, " "), "check")

	keys.checkErr, keys.saveErr = nil, errors.New("read only")
	err := set(deskAccess, deskSecret)
	wantErr(t, "not saved", err, keys.saveErr)
	var unsaved *KeysNotSavedError
	if !errors.As(err, &unsaved) || unsaved.Path != "/keys" {
		t.Errorf("not saved: %v", err)
	}
	err = set(deskAccess, "with\nbreak!")
	wantErr(t, "bad form", err, ErrKeysFormat)
	var field *KeyFieldError
	if !errors.As(err, &field) || field.Field != "secret" {
		t.Errorf("the field of a bad key: %v", err)
	}
	keys.place.Environment = true
	wantErr(t, "environment", set(deskAccess, deskSecret), ErrKeysEnvironment)
}

func TestKeysFromATerminalAreUsed(t *testing.T) {
	t.Parallel()

	keys, held := &vault{place: ports.KeyPlace{Present: true}, reloaded: true}, &hold{state: ProblemArchiveKeys}
	applied := 0
	desk := &KeysDesk{Vault: keys, Hold: held, OnChange: func(context.Context) { applied++ }, last: KeysAccepted}
	if err := desk.Sync(t.Context()); err != nil || applied != 1 || held.lifted != 1 || desk.state().State != KeysUnknown {
		t.Errorf("sync: %v, %d times applied, state %+v", err, applied, desk.state())
	}
	keys.reloaded = false
	if err := desk.Sync(t.Context()); err != nil || applied != 1 {
		t.Errorf("unchanged keys were applied: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := desk.Run(ctx, func() bool { return true }); err != nil {
		t.Error(err)
	}
	if text := (&TooOftenError{Wait: time.Second}).Error(); !strings.Contains(text, "1s") {
		t.Errorf("text = %q", text)
	}
}

// serverView is a view of an idle server whose parts are all there but Deno.
func serverView(t *testing.T) (view *ServerView, held *hold, budget *DataCapState, disk *DiskState) {
	t.Helper()
	intake, _, clock := testIntake(t)
	items := []ReadinessItem{{ID: PartYtDlp, OK: true, Required: true}, {ID: PartDeno}}
	gate := &Readiness{Check: func(context.Context, map[string]ReadinessItem) []ReadinessItem { return items }}
	held, budget, disk = &hold{}, &DataCapState{Limit: 100}, &DiskState{Free: 100, Reserve: 10}
	return &ServerView{
		Jobs: &JobDesk{Store: intake.Store, Intake: intake}, Readiness: gate, Hold: held, VideoWorkers: 2, LiveWorkers: 1,
		Disk: func(context.Context) *DiskState { return disk }, DataCap: func(context.Context) *DataCapState { return budget }, Now: clock.now,
	}, held, budget, disk
}

func TestServerViewNotices(t *testing.T) {
	t.Parallel()

	view, held, budget, disk := serverView(t)
	codes := func() string {
		t.Helper()
		overview, err := view.Overview(t.Context(), LocalAdmin())
		wantErr(t, "overview", err, nil)
		var codes []string
		for _, notice := range overview.Notices {
			codes = append(codes, notice.Code)
		}
		return strings.Join(codes, " ")
	}
	wantEqual(t, "before the setup", codes(), NoticeSetup)
	wantErr(t, "refresh", second(view.Readiness.Refresh(t.Context())), nil)
	wantEqual(t, "quiet server", codes(), NoticeDeno)

	budget.Used, disk.Free, held.state = 80, 19, ProblemArchiveKeys
	mustDispatchEnqueue(t, view.Jobs.Store, domain.Job{URL: link(1)})
	job, _, err := view.Jobs.Store.Lease(t.Context(), "w", time.Hour)
	wantErr(t, "lease", err, nil)
	job.State = domain.JobBlocked
	wantErr(t, "block", view.Jobs.Store.Complete(t.Context(), job), nil)
	wantEqual(t, "many problems", codes(), "archive_keys disk_low cap_near blocked deno")
	budget.Used, disk.Free, held.state = 100, 20, ""
	wantEqual(t, "used up", codes(), "cap_full blocked deno")
}

func TestOnlyAdministratorsSeeTheServer(t *testing.T) {
	t.Parallel()

	view, held, _, _ := serverView(t)
	user := testUser(t, 1, false)
	wantErr(t, "overview for nobody", second(view.Overview(t.Context(), Actor{})), ErrNoActor)
	overview, err := view.Overview(t.Context(), user)
	wantErr(t, "overview for a user", err, nil)
	if overview.Stats != nil || overview.Disk != nil || overview.DataCap != nil || overview.Notices != nil {
		t.Errorf("a user sees %+v", overview)
	}
	setup := &SetupDesk{Readiness: view.Readiness, Hold: held}
	settings := &SettingsDesk{Read: func() Settings { return Settings{File: "f"} }}
	for actor, want := range map[Actor]error{{}: ErrNoActor, user: ErrAdminOnly, LocalAdmin(): nil} {
		wantErr(t, "setup", second(setup.Report(t.Context(), actor)), want)
		wantErr(t, "check", second(setup.Check(t.Context(), actor)), want)
		wantErr(t, "settings", second(settings.Get(t.Context(), actor)), want)
	}
	report, err := setup.Check(t.Context(), LocalAdmin())
	wantErr(t, "check", err, nil)
	wantEqual(t, "ready without a recommended part", report.Ready, true)
	wantEqual(t, "state of the recommended part", report.Items[1].State, PartMissing)
}

// settlingRunner is a runner with both optional parts of a video job.
type settlingRunner struct {
	Archiver
	settled, stored int
}

func (r *settlingRunner) Settled(context.Context, string, Options) (Report, bool) {
	r.settled++
	return Report{}, true
}

func (r *settlingRunner) OutcomeStored(context.Context) { r.stored++ }

// The wrapper of the hub must not hide that a job can be settled without its site,
// also during a pause, nor keep what a finished download left on the disk.
func TestHubKeepsTheOptionalPartsOfARunner(t *testing.T) {
	t.Parallel()

	inner := &settlingRunner{}
	for _, test := range []struct {
		runner  ArchiveJobRunner
		settled bool
	}{{inner, true}, {&LiveArchiver{}, false}} {
		runner, err := (&ProgressHub{}).Runner(func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return test.runner, nil
		})(t.Context(), domain.Job{ID: "j"}, nil)
		wantErr(t, "runner", err, nil)
		first, ok := runner.(archiveFirst)
		wantEqual(t, "archiveFirst", ok, true)
		_, settled := first.Settled(t.Context(), link(1), Options{})
		wantEqual(t, "settled", settled, test.settled)
		keeper, ok := runner.(outcomeKeeper)
		wantEqual(t, "outcomeKeeper", ok, true)
		keeper.OutcomeStored(t.Context())
	}
	wantEqual(t, "calls", [2]int{inner.settled, inner.stored}, [2]int{1, 1})
}
