package sqlstore

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestBackfillScheduleMigratesAndKeepsLatestTime(t *testing.T) {
	store, channel := migratedBackfillStore(t)
	next := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	if err := store.SetChannelBackfillCheck(t.Context(), channel, "videos", next); err != nil {
		t.Fatal(err)
	}
	if err := store.SetChannelBackfillCheck(t.Context(), channel, "videos", next.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	checks, err := store.ListChannelBackfillChecks(t.Context(), channel.ID)
	if err != nil || len(checks) != 1 || !checks["videos"].Equal(next) {
		t.Fatalf("backfill checks = %v, %v", checks, err)
	}
	if err := store.SetChannelBackfillCheck(t.Context(), channel, "", next); err == nil {
		t.Fatal("empty backfill section accepted")
	}
	if err := store.DeleteChannel(t.Context(), channel.ID); err != nil {
		t.Fatal(err)
	}
	checks, err = store.ListChannelBackfillChecks(t.Context(), channel.ID)
	if err != nil || len(checks) != 0 {
		t.Fatalf("deleted channel backfill checks = %v, %v", checks, err)
	}
}

func migratedBackfillStore(t *testing.T) (*Store, domain.Channel) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "jobs.sqlite")
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	channel := domain.Channel{ID: "channel", URL: "https://example.test/channel", Collection: "test"}
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `DROP TABLE channel_backfill_state; ALTER TABLE channels DROP COLUMN generation; ALTER TABLE channels DROP COLUMN policy_revision; PRAGMA user_version = 10`); err != nil {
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
	channel, err = store.GetChannel(t.Context(), channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	return store, channel
}
