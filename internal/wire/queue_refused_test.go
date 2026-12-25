package wire

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Somebody who connects a cloud drive only after a refusal makes a plan and ends the
// session. The next computer still has to know what not to send.
func TestPlanSavesARefusal(t *testing.T) {
	w, paths := readyWiring(t, false)
	dir := filepath.Join(t.TempDir(), "drive")
	run := openRun(t, w, paths, cli.QueueRunOptions{Backup: dir})
	const url = "https://site.example/v1"
	if _, err := run.store.Enqueue(t.Context(), domain.Job{URL: url, Options: domain.JobOptions{Collection: "mine"}}); err != nil {
		t.Fatal(err)
	}
	job, _, err := run.store.Lease(t.Context(), "worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	job.State, job.ErrorKind, job.ErrorMessage, job.Identifier = domain.JobBlocked, app.ArchiveSpamKind, "appears to be spam", "generic-v1"
	if err := run.store.Store.Complete(t.Context(), job); err != nil { // not the store that copies
		t.Fatal(err)
	}
	plan, err := run.Plan(t.Context(), []string{url}, app.Options{Limit: 1})
	if err != nil || plan.Held.ID != job.ID {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	if err := run.Close(); err != nil {
		t.Fatal(err)
	}
	if got := requireRestored(t, dir, url, domain.JobBlocked); got.ErrorKind != app.ArchiveSpamKind {
		t.Errorf("the copy has %+v", got)
	}
}
