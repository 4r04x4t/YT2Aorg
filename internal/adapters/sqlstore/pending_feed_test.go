package sqlstore

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestPendingFeedMigrationAndAcknowledgement(t *testing.T) {
	store := openMigratedPendingFeedStore(t)
	channel := domain.Channel{ID: "channel", URL: "https://example.test/channel", Collection: "test"}
	channel, err := store.GetChannel(t.Context(), channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	item := ports.ChannelFeedItem{
		ID: "video", URL: "https://example.test/video", Title: "first",
		PublishedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
	}
	if err := store.AddPendingChannelItems(t.Context(), channel, []ports.ChannelFeedItem{item, item}); err != nil {
		t.Fatal(err)
	}
	newer := item
	newer.Title = "updated"
	if err := store.AddPendingChannelItems(t.Context(), channel, []ports.ChannelFeedItem{newer}); err != nil {
		t.Fatal(err)
	}
	if err := store.RemovePendingChannelItem(t.Context(), channel, item); err != nil {
		t.Fatal(err)
	}
	pending, err := store.ListPendingChannelItems(t.Context(), channel.ID, 0)
	if err != nil || len(pending) != 1 || pending[0].Item.Title != newer.Title || !pending[0].Item.PublishedAt.Equal(item.PublishedAt) {
		t.Fatalf("updated pending item = %+v, %v", pending, err)
	}
	if err := store.RemovePendingChannelItem(t.Context(), channel, newer); err != nil {
		t.Fatal(err)
	}
	pending, err = store.ListPendingChannelItems(t.Context(), channel.ID, 0)
	if err != nil || len(pending) != 0 {
		t.Fatalf("acknowledged items = %+v, %v", pending, err)
	}
}

func openMigratedPendingFeedStore(t *testing.T) *Store {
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
	if _, err := store.db.ExecContext(t.Context(), `DROP TABLE channel_backfill_state; DROP TABLE channel_pending_items; ALTER TABLE channels DROP COLUMN generation; ALTER TABLE channels DROP COLUMN policy_revision; PRAGMA user_version = 9`); err != nil {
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
	return store
}
