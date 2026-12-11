package sqlstore

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestChannelRegistryPersistsAndUpdates(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	channel := testChannel(now)
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err := store.GetChannel(t.Context(), channel.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ID != channel.ID || got.Collection != channel.Collection ||
		got.Options.Interval != channel.Options.Interval ||
		got.Options.Chat != domain.ChatMessagesAndAvatars ||
		got.FeedETag != channel.FeedETag || got.DailyVideoCount != 3 {
		t.Fatalf("stored channel = %+v", got)
	}

	now = now.Add(time.Minute)
	got.Collection = "science"
	got.Options.Sections = []string{"videos", "streams"}
	got.Paused = true
	if err := store.UpsertChannel(t.Context(), got); err != nil {
		t.Fatalf("update: %v", err)
	}
	updated, err := store.GetChannel(t.Context(), channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Collection != "science" || !updated.Paused ||
		updated.CreatedAt != got.CreatedAt || len(updated.Options.Sections) != 2 {
		t.Fatalf("updated channel = %+v", updated)
	}
}

func TestChannelRegistryFiltersAndDeletes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	channel := testChannel(now)
	channel.Paused = true
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	other := testChannel(now)
	other.ID = "UC0000000000000000000002"
	other.URL = "https://www.youtube.com/channel/" + other.ID
	other.Auto = false
	other.Paused = false
	now = now.Add(time.Minute)
	if err := store.UpsertChannel(t.Context(), other); err != nil {
		t.Fatalf("other: %v", err)
	}
	auto, err := store.ListChannels(t.Context(), domain.ChannelFilter{AutoOnly: true}, domain.ChannelPage{})
	if err != nil {
		t.Fatal(err)
	}
	if len(auto) != 1 || auto[0].ID != channel.ID {
		t.Fatalf("auto channels = %+v", auto)
	}
	unpaused, err := store.ListChannels(t.Context(), domain.ChannelFilter{
		AutoOnly: true, ExcludePaused: true,
	}, domain.ChannelPage{})
	if err != nil {
		t.Fatal(err)
	}
	if len(unpaused) != 0 {
		t.Fatalf("paused channel leaked: %+v", unpaused)
	}
	page, err := store.ListChannels(t.Context(),
		domain.ChannelFilter{Query: "UC0000000000000000000002"},
		domain.ChannelPage{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0].ID != other.ID {
		t.Fatalf("query page = %+v", page)
	}

	if err := store.DeleteChannel(t.Context(), channel.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetChannel(t.Context(), channel.ID); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Fatalf("deleted channel get = %v", err)
	}
}

func testChannel(now time.Time) domain.Channel {
	return domain.Channel{
		ID:         "UC0000000000000000000001",
		URL:        "https://www.youtube.com/channel/UC0000000000000000000001",
		Collection: "preservation",
		Auto:       true,
		Options: domain.ChannelOptions{
			Sections:    []string{"videos", "shorts", "streams"},
			Interval:    15 * time.Minute,
			Delay:       6 * time.Hour,
			DailyVideos: 20,
			DailyBytes:  20 << 30,
			Backfill:    true,
			Chat:        domain.ChatMessagesAndAvatars,
		},
		FeedETag:         `"feed-v1"`,
		FeedLastModified: "Thu, 10 Dec 2026 11:00:00 GMT",
		NextCheck:        now.Add(15 * time.Minute),
		LastChecked:      now,
		DailyDate:        "2026-12-10",
		DailyVideoCount:  3,
		DailyByteCount:   4_000,
	}
}

func TestListChannelsTreatsSearchMetacharactersLiterally(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	literal := testChannel(time.Now())
	literal.Collection = `set_one%two\three`
	other := testChannel(time.Now())
	other.ID = "UC0000000000000000000002"
	other.Collection = "setXoneAtwoBthree"
	for _, channel := range []domain.Channel{literal, other} {
		if err := store.UpsertChannel(t.Context(), channel); err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{"set_", "one%", `two\three`} {
		t.Run(query, func(t *testing.T) {
			channels, err := store.ListChannels(t.Context(), domain.ChannelFilter{Query: query}, domain.ChannelPage{})
			if err != nil {
				t.Fatal(err)
			}
			if len(channels) != 1 || channels[0].ID != literal.ID {
				t.Fatalf("query %q returned %+v", query, channels)
			}
		})
	}
}

func TestChannelObservationsDetectNewAndChangedVideo(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	channel := domain.Channel{
		ID:         "UC0000000000000000000001",
		URL:        "https://www.youtube.com/channel/UC0000000000000000000001",
		Collection: "preservation",
		Auto:       true,
	}
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	observation := domain.ChannelObservation{
		ChannelID:    channel.ID,
		VideoID:      "video-1",
		URL:          "https://www.youtube.com/watch?v=video-1",
		Title:        "First",
		Availability: "public",
		PublishedAt:  now.Add(-time.Minute),
	}
	changed, err := store.UpsertObservation(t.Context(), observation)
	if err != nil || !changed {
		t.Fatalf("first observation: changed=%t err=%v", changed, err)
	}
	changed, err = store.UpsertObservation(t.Context(), observation)
	if err != nil || changed {
		t.Fatalf("identical observation: changed=%t err=%v", changed, err)
	}
	now = now.Add(time.Minute)
	observation.Availability = "subscriber_only"
	changed, err = store.UpsertObservation(t.Context(), observation)
	if err != nil || !changed {
		t.Fatalf("availability change: changed=%t err=%v", changed, err)
	}
	got, err := store.GetObservation(t.Context(), channel.ID, observation.VideoID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Availability != "subscriber_only" || got.UpdatedAt != now {
		t.Fatalf("observation = %+v", got)
	}
	observations, err := store.ListObservations(t.Context(), channel.ID, domain.ChannelPage{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(observations) != 1 || observations[0].VideoID != observation.VideoID {
		t.Fatalf("observations = %+v", observations)
	}
}

func TestChannelStoreRejectsInvalidAndMissingRows(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	if err := store.UpsertChannel(t.Context(), domain.Channel{}); err == nil {
		t.Fatal("empty channel accepted")
	}
	if _, err := store.ListChannels(t.Context(), domain.ChannelFilter{},
		domain.ChannelPage{Limit: -1}); err == nil {
		t.Fatal("negative page accepted")
	}
	if _, err := store.GetChannel(t.Context(), "missing"); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Fatalf("missing channel = %v", err)
	}
	if err := store.DeleteChannel(t.Context(), "missing"); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Fatalf("delete missing = %v", err)
	}
	if _, err := store.GetObservation(t.Context(), "missing", "video"); !errors.Is(err, domain.ErrObservationNotFound) {
		t.Fatalf("missing observation = %v", err)
	}
	changed, err := store.UpsertObservation(t.Context(), domain.ChannelObservation{
		ChannelID: "missing", VideoID: "video", URL: "https://example.test/video",
	})
	if !errors.Is(err, domain.ErrChannelNotFound) || changed {
		t.Fatalf("unknown channel observation: changed=%t err=%v", changed, err)
	}
	_, err = store.UpsertObservation(t.Context(), domain.ChannelObservation{})
	if err == nil {
		t.Fatal("empty observation accepted")
	}
}

func TestChannelStoreSurfacesClosedDatabaseAndCorruptRows(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	channel := testChannel(time.Now())
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	observation := domain.ChannelObservation{
		ChannelID: channel.ID,
		VideoID:   "video",
		URL:       "https://example.test/video",
	}
	if _, err := store.UpsertObservation(t.Context(), observation); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(),
		`UPDATE channels SET options = '{' WHERE id = ?`, channel.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetChannel(t.Context(), channel.ID); err == nil {
		t.Fatal("corrupt channel options decoded")
	}
	if _, err := store.db.ExecContext(t.Context(),
		`UPDATE channels SET options = '{}', created_at = 'bad' WHERE id = ?`, channel.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetChannel(t.Context(), channel.ID); err == nil {
		t.Fatal("corrupt channel time decoded")
	}
	if _, err := store.db.ExecContext(t.Context(),
		`UPDATE channel_observations SET published_at = 'bad'
		 WHERE channel_id = ? AND video_id = ?`, channel.ID, observation.VideoID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetObservation(t.Context(), channel.ID, observation.VideoID); err == nil {
		t.Fatal("corrupt observation decoded")
	}

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	operations := []func() error{
		func() error { return store.UpsertChannel(t.Context(), channel) },
		func() error { _, err := store.GetChannel(t.Context(), channel.ID); return err },
		func() error {
			_, err := store.ListChannels(t.Context(), domain.ChannelFilter{}, domain.ChannelPage{})
			return err
		},
		func() error { return store.DeleteChannel(t.Context(), channel.ID) },
		func() error {
			_, err := store.UpsertObservation(t.Context(), observation)
			return err
		},
		func() error {
			_, err := store.GetObservation(t.Context(), channel.ID, observation.VideoID)
			return err
		},
		func() error {
			_, err := store.ListObservations(t.Context(), channel.ID, domain.ChannelPage{})
			return err
		},
	}
	for i, operation := range operations {
		if err := operation(); err == nil {
			t.Errorf("closed operation %d succeeded", i)
		}
	}
}

func TestChannelSchemaMigratesFromVersionOne(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "jobs.sqlite")
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.db.ExecContext(t.Context(), `
		DROP TABLE channel_observations;
		DROP TABLE channels;
		DROP TABLE site_cooldowns;
		DROP TABLE live_segments;
		ALTER TABLE jobs DROP COLUMN kind;
		ALTER TABLE jobs DROP COLUMN live_from_start;
		ALTER TABLE jobs DROP COLUMN first_captured_at;
		PRAGMA user_version = 1;
	`)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("migrate v1 database: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	channel := testChannel(time.Now())
	if err := reopened.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatalf("use migrated channel store: %v", err)
	}
}
