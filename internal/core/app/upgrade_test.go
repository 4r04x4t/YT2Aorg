package app

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// oldQueue makes the database of testdata/queue-v4.sql and returns its path and its
// jobs, each as the text of all columns.
func oldQueue(t *testing.T) (path string, jobs map[string]string) {
	t.Helper()
	script, err := os.ReadFile(filepath.Join("testdata", "queue-v4.sql"))
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "jobs.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(t.Context(), string(script)); err != nil {
		t.Fatal(err)
	}
	return path, jobRows(t, db)
}

func jobRows(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT * FROM jobs`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	jobs := map[string]string{}
	for rows.Next() {
		values, targets := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for i, column := range columns {
			_, _ = fmt.Fprintf(&text, "%s=%v ", column, values[i])
		}
		jobs[fmt.Sprint(values[0])] = text.String()
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return jobs
}

// rest dispatches until nothing is runnable and compares the number of jobs per state.
func rest(t *testing.T, d *Dispatcher, want map[domain.JobState]int) {
	t.Helper()
	for range 60 {
		handled, err := d.DispatchNext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if handled {
			continue
		}
		got := map[domain.JobState]int{}
		for _, job := range storedJobs(t, d.Store) {
			got[job.State]++
		}
		if !maps.Equal(got, want) {
			t.Errorf("jobs per state: %v, want %v", got, want)
		}
		return
	}
	t.Fatal("the queue does not come to rest")
}

// openOldQueue opens the database of oldQueue with this program and checks that every
// job is as it was.
func openOldQueue(t *testing.T, now func() time.Time) *sqlstore.Store {
	t.Helper()
	path, before := oldQueue(t)
	store, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(now), sqlstore.WithoutFlush())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	after := jobRows(t, db)
	if len(before) != 19 || len(after) != len(before) {
		t.Fatalf("%d jobs before and %d after the upgrade", len(before), len(after))
	}
	for id, job := range before {
		if after[id] != job {
			t.Errorf("%s was changed:\n%s\n%s", id, job, after[id])
		}
	}
	return store
}

// The server is stopped with a full queue, the program is replaced, and the server
// starts again: every job is as it was, the pause of the site holds, and then the
// queue goes on to its end.
func TestQueueGoesOnAfterAnUpgrade(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 20, 0, 0, time.UTC)
	store := openOldQueue(t, func() time.Time { return now })

	e := newEnv()
	for _, id := range []string{"leased00", "download", "uploadin", "verifyin", "waiting0", "queued00", "queued01", "queued02", "queued03", "queued04"} {
		url := "https://www.youtube.com/watch?v=old" + id
		e.resolver.infos[url] = testInfo("old"+id, url)
		e.downloader.infos[url] = e.resolver.infos[url]
	}
	other := testInfo("video", "https://example.test/video")
	other.Extractor = "generic"
	e.resolver.infos[other.WebpageURL], e.downloader.infos[other.WebpageURL] = other, other
	e.resolver.entries[other.WebpageURL] = []ports.Entry{{ID: other.ID, Extractor: other.Extractor, URL: other.WebpageURL}}
	// The old program was killed while archive.org had only a part of this one.
	e.archive.existing["youtube-olduploadin"] = domain.ExistingItem{Identifier: "youtube-olduploadin"}
	archiver := e.archiver(t)
	d := &Dispatcher{
		Store: store, Owner: "new-worker", Kinds: []domain.JobKind{domain.JobVideo}, Now: func() time.Time { return now }, Wait: noWait,
		Cooldown: &SiteCooldown{}, Sweep: &PauseSweep{Archived: ArchivedVideos{Archive: e.archive, Items: e.items}},
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil },
	}
	// Everything of the paused site waits, the video of the other site is archived, and
	// what had ended stays as it was. The live job is not for this worker.
	rest(t, d, map[domain.JobState]int{domain.JobQueued: 11, domain.JobDone: 2, domain.JobFailed: 1, domain.JobSkipped: 1,
		domain.JobBlocked: 3, domain.JobCancelled: 1})
	if len(e.resolver.probed) != 1 {
		t.Errorf("asked during the pause: %v", e.resolver.probed)
	}
	now = now.Add(time.Hour)
	rest(t, d, map[domain.JobState]int{domain.JobQueued: 1, domain.JobDone: 11, domain.JobFailed: 1, domain.JobSkipped: 1,
		domain.JobBlocked: 4, domain.JobCancelled: 1})
	if job := mustGetJob(t, store, "uploadin"); job.State != domain.JobBlocked || len(e.archive.uploaded) != 10 {
		t.Errorf("the interrupted upload is %s, %s; %d uploads", job.State, job.ErrorKind, len(e.archive.uploaded))
	}
	if segments, err := store.ListLiveSegments(t.Context(), "live0000"); err != nil || len(segments) != 1 {
		t.Errorf("segments = %v, %v", segments, err)
	}
	// What the old rules had refused follows the new ones when it is retried.
	for id, video := range map[string]struct {
		availability string
		state        domain.JobState
	}{"blockacc": {"unlisted", domain.JobDone}, "blockage": {"needs_auth", domain.JobNeedsSession}} {
		info := testInfo("old"+id, "https://www.youtube.com/watch?v=old"+id)
		info.Availability = video.availability
		e.resolver.infos[info.WebpageURL], e.downloader.infos[info.WebpageURL] = info, info
		if err := store.Retry(t.Context(), id, now); err != nil {
			t.Fatal(err)
		}
		mustDispatch(t, d)
		if job := mustGetJob(t, store, id); job.State != video.state {
			t.Errorf("%s is %s (%s) after a retry, want %s", id, job.State, job.ErrorKind, video.state)
		}
	}
}
