package sqlstore

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestChannelWritesRejectStalePolicyAndReplacement(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	channel := testChannel(now)
	if err := store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	old, err := store.GetChannel(t.Context(), channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetChannelPaused(t.Context(), channel.ID, true); err != nil {
		t.Fatal(err)
	}
	old.Collection = "changed"
	old.DailyVideoCount = 99
	if err := store.UpdateChannelPolicy(t.Context(), old); !errors.Is(err, domain.ErrChannelChanged) {
		t.Fatalf("stale policy update = %v", err)
	}
	if err := store.UpdateChannelScan(t.Context(), old); !errors.Is(err, domain.ErrChannelChanged) {
		t.Fatalf("stale scan update = %v", err)
	}
	current, err := store.GetChannel(t.Context(), channel.ID)
	if err != nil || !current.Paused || current.Collection != channel.Collection ||
		current.DailyVideoCount != channel.DailyVideoCount || current.UserID != channel.UserID {
		t.Fatalf("channel changed by stale write: %+v, %v", current, err)
	}
	assertReplacementRejectsOldSnapshot(t, store, channel, current)
}

func TestPauseAndDeleteRequireCurrentChannelSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	channel := testChannel(now)
	if err := store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	stale, err := store.GetChannel(t.Context(), channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetChannelPausedIfCurrent(t.Context(), stale, true); err != nil {
		t.Fatal(err)
	}
	current, err := store.GetChannel(t.Context(), channel.ID)
	if err != nil || !current.Paused || current.PolicyRevision == stale.PolicyRevision {
		t.Fatalf("pause did not update the current policy revision: %+v, %v", current, err)
	}
	for _, err := range []error{
		store.SetChannelPausedIfCurrent(t.Context(), stale, false),
		store.DeleteChannelIfCurrent(t.Context(), stale),
	} {
		if !errors.Is(err, domain.ErrChannelChanged) {
			t.Fatalf("stale channel action = %v, want channel changed", err)
		}
	}
	if err := store.DeleteChannelIfCurrent(t.Context(), current); err != nil {
		t.Fatalf("delete current channel: %v", err)
	}
	if err := store.SetChannelPausedIfCurrent(t.Context(), current, false); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Fatalf("pause deleted channel = %v, want not found", err)
	}
	if err := store.DeleteChannelIfCurrent(t.Context(), current); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Fatalf("delete deleted channel = %v, want not found", err)
	}
	if err := store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteChannelIfCurrent(t.Context(), current); !errors.Is(err, domain.ErrChannelChanged) {
		t.Fatalf("delete replacement channel = %v, want channel changed", err)
	}
}

func assertReplacementRejectsOldSnapshot(t *testing.T, store *Store, channel, current domain.Channel) {
	t.Helper()
	if err := store.DeleteChannel(t.Context(), channel.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateChannelScan(t.Context(), current); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Fatalf("deleted scan update = %v", err)
	}
	if err := store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	replacement, err := store.GetChannel(t.Context(), channel.ID)
	if err != nil || replacement.Generation == current.Generation {
		t.Fatalf("replacement generation = %+v, %v", replacement, err)
	}
	assertStaleChannelWritesRejected(t, store, current)
}

func assertStaleChannelWritesRejected(t *testing.T, store *Store, stale domain.Channel) {
	t.Helper()
	item := ports.ChannelFeedItem{ID: "one", URL: "https://example.test/one"}
	_, enqueueErr := store.EnqueueForChannel(t.Context(), stale, domain.Job{
		URL: item.URL, Options: domain.JobOptions{ChannelID: stale.ID},
	})
	_, observationErr := store.UpsertChannelObservation(t.Context(), stale, domain.ChannelObservation{
		ChannelID: stale.ID, VideoID: item.ID, URL: item.URL,
	})
	for _, err := range []error{
		store.UpdateChannelScan(t.Context(), stale),
		store.AddPendingChannelItems(t.Context(), stale, []ports.ChannelFeedItem{item}),
		store.RemovePendingChannelItem(t.Context(), stale, item),
		store.SetChannelBackfillCheck(t.Context(), stale, "videos", time.Now().Add(time.Hour)),
		enqueueErr, observationErr,
	} {
		if !errors.Is(err, domain.ErrChannelChanged) {
			t.Fatalf("replacement accepted stale work: %v", err)
		}
	}
	pending, err := store.ListPendingChannelItems(t.Context(), stale.ID, 0)
	if err != nil || len(pending) != 0 {
		t.Fatalf("replacement received stale items: %+v, %v", pending, err)
	}
}

func TestChannelRevisionMigrationPreservesExistingChannel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.sqlite")
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}

	channel := testChannel(time.Now())
	if err := store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `ALTER TABLE channels DROP COLUMN generation;
		ALTER TABLE channels DROP COLUMN policy_revision; PRAGMA user_version = 11`); err != nil {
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
	got, err := store.GetChannel(t.Context(), channel.ID)
	if err != nil || got.Generation == "" || got.PolicyRevision != 0 || got.UserID != channel.UserID {
		t.Fatalf("migrated channel = %+v, %v", got, err)
	}
}

func TestChannelScopedWritesRejectWrongOrMissingChannel(t *testing.T) {
	store := openTestStore(t, time.Now)
	channel := testChannel(time.Now())
	if err := store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	current, err := store.GetChannel(t.Context(), channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnqueueForChannel(t.Context(), current, domain.Job{
		URL: "https://example.test/one", Options: domain.JobOptions{ChannelID: "other"},
	}); err == nil {
		t.Fatal("job with another channel was accepted")
	}
	if _, err := store.UpsertChannelObservation(t.Context(), current, domain.ChannelObservation{
		ChannelID: "other", VideoID: "one", URL: "https://example.test/one",
	}); err == nil {
		t.Fatal("observation with another channel was accepted")
	}
	if err := store.DeleteChannel(t.Context(), channel.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.SetChannelPaused(t.Context(), channel.ID, true); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Fatalf("pause missing channel = %v", err)
	}
	if _, err := store.EnqueueForChannel(t.Context(), current, domain.Job{
		URL: "https://example.test/one", Options: domain.JobOptions{ChannelID: current.ID},
	}); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Fatalf("enqueue missing channel = %v", err)
	}
}
