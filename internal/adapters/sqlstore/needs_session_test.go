package sqlstore

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestMigrationFromVersionFivePreservesJobsAndIndexesNeedsSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.sqlite")
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	job := mustEnqueue(t, store, domain.Job{URL: "https://example.test/first"})
	_, err = store.db.ExecContext(t.Context(), `
		DROP TABLE channel_backfill_state;
		DROP TABLE channel_pending_items;
		ALTER TABLE channels DROP COLUMN generation;
		ALTER TABLE channels DROP COLUMN policy_revision;
		ALTER TABLE cookie_sessions DROP COLUMN cooldown_until;
		DROP INDEX jobs_unfinished_url;
		CREATE UNIQUE INDEX jobs_unfinished_url ON jobs(url)
		WHERE state IN ('queued', 'leased', 'downloading', 'uploading', 'verifying', 'blocked');
		PRAGMA user_version = 5;`)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	leased := mustLease(t, store, "worker")
	if leased.ID != job.ID {
		t.Fatalf("migrated job = %q, want %q", leased.ID, job.ID)
	}
	leased.State = domain.JobNeedsSession
	if err := store.Complete(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
	other := mustEnqueue(t, store, domain.Job{URL: "https://example.test/second"})
	if _, err := store.db.ExecContext(t.Context(), `UPDATE jobs SET url = ? WHERE id = ?`, job.URL, other.ID); err == nil {
		t.Fatal("migrated index allowed a duplicate of a parked job")
	}
	if err := store.Retry(t.Context(), job.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
}
