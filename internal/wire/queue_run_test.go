package wire

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/queuebackup"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// readyWiring is a computer with keys and a fake yt-dlp. archive.org rejects the
// keys when rejected is set.
func readyWiring(t *testing.T, rejected bool) (*wiring, config.Paths) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	sys, _ := testSystem(t)
	sys.Now = time.Now
	if rejected {
		sys.ArchiveOptions, _ = rejectingArchive(t)
	}
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	script := `#!/bin/sh
for url; do :; done
echo '{"_type":"video","id":"v1","extractor":"site","webpage_url":"'"$url"'","title":"T"}'
`
	if err := os.WriteFile(filepath.Join(w.tools(paths).BinDir(), "yt-dlp"), []byte(script), 0o700); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	if _, err := w.SaveCredentials(t.Context(), "ACCESSKEY1", "SECRETKEY1"); err != nil {
		t.Fatal(err)
	}
	return w, paths
}

func openRun(t *testing.T, w *wiring, paths config.Paths, options cli.QueueRunOptions) *queueRunner {
	t.Helper()
	cfg := config.Default()
	cfg.Server.Poll = config.Duration(time.Millisecond)
	runner, err := w.newQueueRun(t.Context(), cfg, paths, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runner.Close() })
	return runner.(*queueRunner)
}

func requireRestored(t *testing.T, dir, url string, state domain.JobState) domain.Job {
	t.Helper()
	path := filepath.Join(t.TempDir(), "jobs.sqlite")
	newest, err := (&queuebackup.Drive{Dir: dir}).Newest(t.Context())
	if err == nil {
		err = newest.WriteTo(path)
	}
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlstore.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	jobs, err := store.List(t.Context(), domain.JobFilter{Query: url}, domain.JobPage{})
	if err != nil || len(jobs) != 1 || jobs[0].State != state {
		t.Fatalf("the copy holds %+v, %v; want %s as %s", jobs, err, url, state)
	}
	return jobs[0]
}

// The copy must know what an upload sends before it is sent: that is the proof
// that an unfinished item is the user's own when the computer vanishes.
func TestSavedStoreCopiesBeforeEachFile(t *testing.T) {
	w, paths := readyWiring(t, false)
	backup := filepath.Join(t.TempDir(), "MyDrive", "YT2Aorg")
	run := openRun(t, w, paths, cli.QueueRunOptions{Backup: backup})
	ctx, store := t.Context(), run.store
	const url = "https://site.example/v1"
	if _, err := store.Enqueue(ctx, domain.Job{URL: url}); err != nil {
		t.Fatal(err)
	}
	job, _, err := store.Lease(ctx, "worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	job.State, job.Options.Upload = domain.JobDownloading, &domain.UploadJournal{} // nothing was sent yet
	if err := store.Update(ctx, job); err != nil {
		t.Fatal(err)
	}
	if _, err := (&queuebackup.Drive{Dir: backup}).Newest(ctx); !errors.Is(err, domain.ErrNoQueueCopy) {
		t.Errorf("a download was worth a copy: %v", err)
	}
	journal := domain.UploadJournal{Identifier: "site-v1"}.Announce(domain.SentFile{Name: "v1.info.json", Size: 7, MD5: "x"})
	job.State, job.Options.Upload = domain.JobUploading, &journal
	if err := store.Update(ctx, job); err != nil {
		t.Fatal(err)
	}
	copied := requireRestored(t, backup, url, domain.JobUploading)
	if copied.Options.Upload == nil || !copied.Options.Upload.Mentions("v1.info.json") {
		t.Errorf("the copy does not know the file: %+v", copied.Options.Upload)
	}
	job.State = domain.JobDone
	if err := store.Complete(ctx, job); err != nil {
		t.Fatal(err)
	}
	requireRestored(t, backup, url, domain.JobDone)
}

func TestQueueRunSavesTheListAndTheResult(t *testing.T) {
	w, paths := readyWiring(t, true)
	backup := t.TempDir()
	var outcomes []app.QueueOutcome
	run := openRun(t, w, paths, cli.QueueRunOptions{Backup: backup, MaxWait: time.Minute,
		OnOutcome: func(o app.QueueOutcome) { outcomes = append(outcomes, o) }})
	const url = "https://site.example/v1"
	if _, err := run.store.Enqueue(t.Context(), domain.Job{URL: url}); err != nil {
		t.Fatal(err)
	}
	report, err := run.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if report.End != app.QueueHeld || report.Problem != "archive_keys" || len(outcomes) != 1 {
		t.Errorf("report = %+v, outcomes %+v; want the run to end at the rejected keys", report, outcomes)
	}
	requireRestored(t, backup, url, domain.JobQueued)
}

// The copy is an extra. A full or missing drive must not stop the archiving.
func TestQueueRunGoesOnWithoutItsBackup(t *testing.T) {
	w, paths := readyWiring(t, false)
	backup := filepath.Join(t.TempDir(), "drive")
	var problems []error
	run := openRun(t, w, paths, cli.QueueRunOptions{Backup: backup, OnProblem: func(err error) { problems = append(problems, err) }})
	if err := os.RemoveAll(backup); err != nil {
		t.Fatal(err)
	}
	report, err := run.Run(t.Context())
	if err != nil || report.End != app.QueueFinished {
		t.Errorf("report = %+v, %v", report, err)
	}
	if len(problems) != 1 || !strings.Contains(problems[0].Error(), backup) {
		t.Errorf("problems = %v, want one that names the directory", problems)
	}
	if _, err := w.newQueueRun(t.Context(), config.Default(), paths, cli.QueueRunOptions{Backup: "/dev/null/x"}); !errors.Is(err, domain.ErrQueueCopyUnreachable) {
		t.Errorf("a directory that cannot exist: %v, want ErrQueueCopyUnreachable", err)
	}
}

// takenBy lets another computer go on with the copy in dir.
func takenBy(t *testing.T, dir string) {
	t.Helper()
	if err := (&queuebackup.Drive{Dir: dir, Session: "another computer"}).Take(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// Google kept the first machine running after all, and the user began a second
// session. From then on every file that the first one sends would replace a file
// of the second.
func TestQueueRunStopsWhenAnotherSessionHasTheCopy(t *testing.T) {
	w, paths := readyWiring(t, false)
	backup := t.TempDir()
	run := openRun(t, w, paths, cli.QueueRunOptions{Backup: backup, OnProblem: func(err error) { t.Error(err) }})
	ctx, store := t.Context(), run.store
	const url = "https://site.example/v1"
	if _, err := store.Enqueue(ctx, domain.Job{URL: url}); err != nil {
		t.Fatal(err)
	}
	job, _, err := store.Lease(ctx, "worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	journal := domain.UploadJournal{Identifier: "site-v1"}.Announce(domain.SentFile{Name: "v1.info.json", Size: 7, MD5: "x"})
	job.State, job.Options.Upload = domain.JobUploading, &journal
	if err := store.Update(ctx, job); err != nil {
		t.Fatal(err)
	}
	takenBy(t, backup)
	// The file is announced, and only sent when that worked.
	if err := store.Update(ctx, job); !errors.Is(err, domain.ErrQueueCopyTakenOver) {
		t.Errorf("Update() = %v, want ErrQueueCopyTakenOver", err)
	}
	report, err := run.Run(ctx)
	if err != nil || report.End != app.QueueTakenOver {
		t.Errorf("report = %+v, %v", report, err)
	}
	for what, err := range map[string]error{
		"Plan": second(run.Plan(ctx, nil, app.Options{})), "Fill": second(run.Fill(ctx, []string{url}, app.Options{}, true)),
	} {
		if !errors.Is(err, domain.ErrQueueCopyTakenOver) {
			t.Errorf("%s() = %v, want ErrQueueCopyTakenOver", what, err)
		}
	}
	if err := run.Close(); err != nil {
		t.Error(err)
	}
	if _, err := w.newQueueRun(ctx, config.Default(), paths, cli.QueueRunOptions{Backup: backup}); !errors.Is(err, domain.ErrQueueCopyTakenOver) {
		t.Errorf("the next run: %v, want ErrQueueCopyTakenOver", err)
	}
}

func second[T any](_ T, err error) error { return err }

// The renewal finds the other session also while a long upload sends one file.
func TestQueueRunNoticesAnotherSessionByItself(t *testing.T) {
	w, paths := readyWiring(t, false)
	backup := t.TempDir()
	cfg := config.Default()
	cfg.Server.Lease = config.Duration(40 * time.Millisecond)
	opened, err := w.newQueueRun(t.Context(), cfg, paths, cli.QueueRunOptions{Backup: backup})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = opened.Close() }()
	takenBy(t, backup)
	select {
	case <-opened.(*queueRunner).lost.Done():
	case <-time.After(30 * time.Second):
		t.Error("the run goes on")
	}
}

func TestPlanNeedsNoKeysAndQueuesNothing(t *testing.T) {
	w, paths := readyWiring(t, false)
	home, err := w.sys.Home()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(home, ".config", "internetarchive")); err != nil {
		t.Fatal(err)
	}
	var steps int
	run := openRun(t, w, paths, cli.QueueRunOptions{Backup: filepath.Join(t.TempDir(), "drive"), OnStep: func(app.QueueStep) { steps++ }})
	plan, err := run.Plan(t.Context(), []string{"https://site.example/v1"}, app.Options{Limit: 3})
	if err != nil || len(plan.Results) != 1 || steps == 0 {
		t.Errorf("plan = %+v, %v after %d steps", plan, err, steps)
	}
	if outlook, err := run.store.Outlook(t.Context()); err != nil || outlook.Videos != 0 {
		t.Errorf("the plan has queued something: %+v, %v", outlook, err)
	}
}

// restoring returns what a new computer does with the copy in dir. Its lease is
// short, so that a session which still seems to work is waited for in no time.
func restoring(t *testing.T, w *wiring, paths config.Paths, dir string) (cli.Restored, error) {
	t.Helper()
	cfg := config.Default()
	cfg.Server.Lease = config.Duration(40 * time.Millisecond)
	return w.restoreQueue(t.Context(), cfg, paths, cli.RestoreOptions{Dir: dir})
}

func requireHow(t *testing.T, got cli.Restored, err error, want cli.RestoreHow) {
	t.Helper()
	if err != nil || got.How != want {
		t.Fatalf("restored = %+v, %v; want %q", got, err, want)
	}
}

func TestRestoreQueue(t *testing.T) {
	w, paths := readyWiring(t, false)
	backup := t.TempDir()
	got, err := restoring(t, w, paths, backup)
	requireHow(t, got, err, cli.RestoredNothing)
	run := openRun(t, w, paths, cli.QueueRunOptions{Backup: backup})
	const url = "https://site.example/v1"
	if _, err := run.store.Enqueue(t.Context(), domain.Job{URL: url}); err != nil {
		t.Fatal(err)
	}
	if err := run.store.PauseSite(t.Context(), "youtube.com", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(run.store.copies.save(t.Context()), run.Close()); err != nil {
		t.Fatal(err)
	}
	got, err = restoring(t, w, paths, backup)
	requireHow(t, got, err, cli.RestoredOwn)

	// A trial run on the new computer has left an empty queue, and perhaps a pause.
	fresh, freshPaths := readyWiring(t, false)
	trial := openRun(t, fresh, freshPaths, cli.QueueRunOptions{})
	if err := errors.Join(trial.store.PauseSite(t.Context(), "b.example", time.Now().Add(time.Hour)), trial.Close()); err != nil {
		t.Fatal(err)
	}
	got, err = restoring(t, fresh, freshPaths, backup)
	requireHow(t, got, err, cli.RestoredAll)
	if got.Stats.ByState[domain.JobQueued] != 1 || time.Since(got.SavedAt) > time.Minute {
		t.Errorf("restored %+v", got)
	}
	next := openRun(t, fresh, freshPaths, cli.QueueRunOptions{Backup: backup})
	pauses, err := next.store.SitePauses(t.Context())
	if err != nil || len(pauses) != 2 {
		t.Errorf("pauses = %v, %v; want those of both queues", pauses, err)
	}
	// The copy belongs to the new computer now.
	if _, err := w.newQueueRun(t.Context(), config.Default(), paths, cli.QueueRunOptions{Backup: backup}); !errors.Is(err, domain.ErrQueueCopyInUse) {
		t.Errorf("the first computer: %v, want ErrQueueCopyInUse", err)
	}

	outside := config.Default()
	outside.Server.Database = "../x"
	if _, err := fresh.restoreQueue(t.Context(), outside, freshPaths, cli.RestoreOptions{Dir: backup}); err == nil {
		t.Error("a database outside the data directory was accepted")
	}
}

// The user remembers the copy only after the new session has begun. The proof in
// the copy must not be lost, and the new list neither.
func TestRestoreTakesOverUploads(t *testing.T) {
	w, paths := readyWiring(t, false)
	backup := t.TempDir()
	first := openRun(t, w, paths, cli.QueueRunOptions{Backup: backup})
	const cut, waits = "https://site.example/cut", "https://site.example/waits"
	journal := domain.UploadJournal{Identifier: "site-cut"}.Announce(domain.SentFile{Name: "cut.info.json", Size: 7, MD5: "x"})
	for _, job := range []domain.Job{{URL: cut, Options: domain.JobOptions{Upload: &journal}}, {URL: waits}} {
		if _, err := first.store.Enqueue(t.Context(), job); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(first.store.copies.save(t.Context()), first.Close()); err != nil {
		t.Fatal(err)
	}

	fresh, freshPaths := readyWiring(t, false)
	next := openRun(t, fresh, freshPaths, cli.QueueRunOptions{})
	if _, err := next.store.Enqueue(t.Context(), domain.Job{URL: "https://site.example/new"}); err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
	// Without reading the copy, nothing may replace it.
	if _, err := fresh.newQueueRun(t.Context(), config.Default(), freshPaths, cli.QueueRunOptions{Backup: backup}); !errors.Is(err, domain.ErrQueueCopyTakenOver) {
		t.Errorf("err = %v, want ErrQueueCopyTakenOver", err)
	}
	got, err := restoring(t, fresh, freshPaths, backup)
	requireHow(t, got, err, cli.RestoredUploads)
	if got.Uploads != 1 {
		t.Errorf("restored %+v", got)
	}
	after := openRun(t, fresh, freshPaths, cli.QueueRunOptions{Backup: backup})
	jobs, err := after.store.List(t.Context(), domain.JobFilter{States: []domain.JobState{domain.JobQueued}}, domain.JobPage{})
	if err != nil || len(jobs) != 2 {
		t.Fatalf("jobs = %+v, %v; want the new video and the one that was cut off", jobs, err)
	}
	if err := after.store.copies.save(t.Context()); err != nil {
		t.Fatal(err)
	}
	if copied := requireRestored(t, backup, cut, domain.JobQueued); copied.Options.Upload == nil {
		t.Error("the new copy has lost the proof")
	}
}

func TestRestoreRefusesWhileAnotherSessionWorks(t *testing.T) {
	w, paths := readyWiring(t, false)
	backup := t.TempDir()
	run := openRun(t, w, paths, cli.QueueRunOptions{Backup: backup})
	if err := run.store.copies.save(t.Context()); err != nil {
		t.Fatal(err)
	}
	fresh, freshPaths := readyWiring(t, false)
	waited := false
	_, err := fresh.restoreQueue(t.Context(), config.Default(), freshPaths, cli.RestoreOptions{Dir: backup, OnWait: func(left time.Duration) {
		waited = left > 4*time.Minute && left <= 5*time.Minute
		if err := run.store.copies.backup.Renew(t.Context()); err != nil {
			t.Error(err)
		}
	}})
	if !errors.Is(err, domain.ErrQueueCopyInUse) || !waited {
		t.Errorf("err = %v after a wait of 5 minutes: %t", err, waited)
	}
	if _, err := os.Stat(filepath.Join(freshPaths.Data, "jobs.sqlite")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a queue was made: %v", err)
	}
}

// A copy that is whole but no queue, for example of a newer version, must not
// block the computer.
func TestRestoreQueueLeavesWhatItCannotOpen(t *testing.T) {
	w, paths := readyWiring(t, false)
	drive := &queuebackup.Drive{Dir: t.TempDir(), Session: "another computer"}
	backup, err := drive.Open(t.Context(), func(_ context.Context, path string) error {
		return os.WriteFile(path, []byte("this is no database, but it is long enough to look at"), 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(backup.Save(t.Context()), backup.Close(t.Context())); err != nil {
		t.Fatal(err)
	}
	if _, err := restoring(t, w, paths, drive.Dir); !errors.Is(err, domain.ErrQueueCopyDamaged) {
		t.Errorf("err = %v, want ErrQueueCopyDamaged", err)
	}
	if _, err := os.Stat(filepath.Join(paths.Data, "jobs.sqlite")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the broken queue stays: %v", err)
	}
}
