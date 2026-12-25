package wire

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/queuebackup"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// A copy from a newer program is no damaged copy: whoever puts it aside would lose
// what archive.org has refused, and send it again.
func TestRestoreLeavesTheCopyOfANewerProgram(t *testing.T) {
	w, paths := readyWiring(t, false)
	drive := &queuebackup.Drive{Dir: t.TempDir(), Session: "another computer"}
	backup, err := drive.Open(t.Context(), func(ctx context.Context, path string) error {
		store, err := sqlstore.Open(ctx, path)
		if err != nil {
			return err
		}
		if err := store.Close(); err != nil {
			return err
		}
		db, err := sql.Open("sqlite", path)
		if err != nil {
			return err
		}
		_, err = db.ExecContext(ctx, `PRAGMA journal_mode = DELETE; PRAGMA user_version = 999`)
		return errors.Join(err, db.Close())
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(backup.Save(t.Context()), backup.Close(t.Context())); err != nil {
		t.Fatal(err)
	}
	_, err = restoring(t, w, paths, drive.Dir)
	if !errors.Is(err, domain.ErrQueueCopyTooNew) || errors.Is(err, domain.ErrQueueCopyDamaged) {
		t.Errorf("err = %v, want ErrQueueCopyTooNew", err)
	}
	if _, err := os.Stat(filepath.Join(paths.Data, "jobs.sqlite")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a queue was made: %v", err)
	}
}

// A copy from before refusals were remembered comes to the format of now, and what
// archive.org had refused by then stays refused.
func TestRestoreBringsAnOldCopyUpToDate(t *testing.T) {
	w, paths := readyWiring(t, false)
	drive := &queuebackup.Drive{Dir: t.TempDir(), Session: "another computer"}
	backup, err := drive.Open(t.Context(), func(ctx context.Context, path string) error {
		store, err := sqlstore.Open(ctx, path)
		if err != nil {
			return err
		}
		if _, err := store.Enqueue(ctx, domain.Job{URL: "https://site.example/v1"}); err != nil {
			return err
		}
		if err := store.Close(); err != nil {
			return err
		}
		db, err := sql.Open("sqlite", path)
		if err != nil {
			return err
		}
		_, err = db.ExecContext(ctx, `DROP TABLE refused_uploads; DROP TABLE IF EXISTS sent_uploads; DROP TABLE IF EXISTS route_rests; DROP TABLE IF EXISTS route_switches;
			UPDATE jobs SET state = 'failed', error_kind = 'unknown', identifier = 'generic-v1', error_message = 'x appears to be spam';
			PRAGMA journal_mode = DELETE; PRAGMA user_version = 13`)
		return errors.Join(err, db.Close())
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(backup.Save(t.Context()), backup.Close(t.Context())); err != nil {
		t.Fatal(err)
	}
	got, err := restoring(t, w, paths, drive.Dir)
	requireHow(t, got, err, cli.RestoredAll)
	run := openRun(t, w, paths, cli.QueueRunOptions{})
	refusal, known, err := run.store.Refusal(t.Context(), "generic-v1")
	if err != nil || !known || !refusal.Spam {
		t.Errorf("refusal = %+v, %t, %v", refusal, known, err)
	}
	if outlook, err := run.store.Outlook(t.Context()); err != nil || outlook.SpamHold == "" {
		t.Errorf("outlook = %+v, %v", outlook, err)
	}
}
