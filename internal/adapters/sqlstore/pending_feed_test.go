package sqlstore

import (
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func mustObservation(t *testing.T, store *Store, channel domain.Channel, id string) domain.ChannelObservation {
	t.Helper()
	video, err := store.GetObservation(t.Context(), channel.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	return video
}

func TestPendingItemsAreStoredWithTheirOrigin(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, channel := openChannel(t, func() time.Time { return now })
	published := now.Add(-time.Hour)
	items := []ports.ChannelFeedItem{
		{ID: "new", URL: "https://example.test/new", Title: "New", PublishedAt: published},
		{URL: "https://example.test/no-id"},
	}
	settled, err := store.AddPendingChannelItems(t.Context(), channel, items)
	if err != nil || settled != 0 {
		t.Fatalf("first batch = %d, %v", settled, err)
	}
	if got := mustObservation(t, store, channel, "new"); got.Availability != ports.ObservationPending || got.Title != "New" ||
		!got.PublishedAt.Equal(published) || !got.UpdatedAt.Equal(got.CreatedAt) {
		t.Fatalf("new item = %+v", got)
	}
	if got := mustObservation(t, store, channel, "https://example.test/no-id"); got.Availability != ports.ObservationPending {
		t.Fatalf("item without an ID = %+v", got)
	}
}

func TestPendingItemsKeepTheirState(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, channel := openChannel(t, func() time.Time { return now })
	published := now.Add(-time.Hour)
	for id, availability := range map[string]string{
		"new": ports.ObservationLive, "done": "public",
		"older": ports.ObservationOlder, "other": ports.ObservationUnselected,
	} {
		if _, err := store.UpsertObservation(t.Context(), domain.ChannelObservation{
			ChannelID: channel.ID, VideoID: id, URL: "https://example.test/" + id,
			Availability: availability, PublishedAt: published,
		}); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(time.Hour)
	again := []ports.ChannelFeedItem{
		{ID: "new", URL: "x"}, {ID: "done", URL: "x"}, {ID: "older", URL: "x"}, {ID: "other", URL: "x"},
	}
	settled, err := store.AddPendingChannelItems(t.Context(), channel, again, ports.ObservationUnselected)
	if err != nil || settled != 2 {
		t.Fatalf("second batch = %d, %v; want done and older settled", settled, err)
	}
	for id, want := range map[string]string{
		"new": ports.ObservationLive, "done": "public",
		"older": ports.ObservationOlder, "other": ports.ObservationPending,
	} {
		if got := mustObservation(t, store, channel, id); got.Availability != want {
			t.Errorf("%s = %q, want %q", id, got.Availability, want)
		}
	}
	if got := mustObservation(t, store, channel, "other"); !got.CreatedAt.Equal(now) || !got.PublishedAt.IsZero() {
		t.Errorf("reopened video did not start over: %+v", got)
	}
	if _, err := store.AddPendingChannelItems(t.Context(), domain.Channel{ID: "missing"}, again); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Errorf("items of an unknown channel = %v", err)
	}
}

// The feed names a video after a listing did. It keeps its state, its age and
// the time of the last look, and becomes known as a dated upload.
func TestPendingItemsTakeOverThePublicationDate(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, channel := openChannel(t, func() time.Time { return now })
	add := func(items ...ports.ChannelFeedItem) {
		t.Helper()
		if _, err := store.AddPendingChannelItems(t.Context(), channel, items); err != nil {
			t.Fatal(err)
		}
	}
	add(ports.ChannelFeedItem{ID: "video", URL: "https://example.test/listed", Title: "Listed"})
	want := mustObservation(t, store, channel, "video")
	now = now.Add(time.Hour)
	want.PublishedAt = now.Add(-2 * time.Hour)
	add(ports.ChannelFeedItem{ID: "video", URL: "https://example.test/feed", PublishedAt: want.PublishedAt})
	add(ports.ChannelFeedItem{ID: "video", URL: "https://example.test/listed"})
	add(ports.ChannelFeedItem{ID: "video", URL: "https://example.test/feed", PublishedAt: now})
	if got := mustObservation(t, store, channel, "video"); got != want {
		t.Fatalf("video = %+v\nwant    %+v", got, want)
	}
}

func TestPendingItemsAreStoredAllOrNothing(t *testing.T) {
	t.Parallel()

	store, channel := openChannel(t, time.Now)
	if _, err := store.db.ExecContext(t.Context(), `CREATE TRIGGER refuse BEFORE INSERT ON channel_observations
		WHEN NEW.video_id = 'second' BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	_, err := store.AddPendingChannelItems(t.Context(), channel, []ports.ChannelFeedItem{
		{ID: "first", URL: "https://example.test/1"}, {ID: "second", URL: "https://example.test/2"},
	})
	if err == nil {
		t.Fatal("failed batch reported success")
	}
	counts, err := store.CountObservations(t.Context(), channel.ID)
	if err != nil || len(counts) != 0 {
		t.Fatalf("half a batch was stored: %v, %v", counts, err)
	}
}

func TestOpenAndCountedObservations(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.October, 1, 12, 0, 0, 0, time.UTC)
	store, channel := openChannel(t, func() time.Time { return now })
	add := func(id, state string, published time.Time) {
		t.Helper()
		if _, err := store.UpsertObservation(t.Context(), domain.ChannelObservation{
			ChannelID: channel.ID, VideoID: id, URL: "https://example.test/" + id,
			Availability: state, PublishedAt: published,
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("old pending", ports.ObservationPending, time.Time{})
	add("old live", ports.ObservationLive, now)
	add("old and too large", ports.ObservationOverLimit, now)
	add("old removed", ports.ObservationUnavailable, now)
	add("old public", "public", now)
	now = now.AddDate(0, 2, 0)
	add("removed", ports.ObservationUnavailable, time.Time{})
	add("public upload", "public", now)
	add("public from a listing", "public", time.Time{})
	add("unknown from a listing", "", time.Time{})

	open, err := store.ListOpenObservations(t.Context(), channel.ID, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, video := range open {
		ids = append(ids, video.VideoID)
	}
	want := []string{"old pending", "old live", "old and too large", "removed", "public upload"}
	if len(ids) != len(want) {
		t.Fatalf("open videos = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("open videos = %v, want %v", ids, want)
		}
	}
	counts, err := store.CountObservations(t.Context(), channel.ID)
	if err != nil || counts["public"] != 3 || counts[ports.ObservationUnavailable] != 2 || counts[""] != 1 {
		t.Fatalf("counts = %v, %v", counts, err)
	}
}

func TestUpsertObservationRecordsEveryLook(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, channel := openChannel(t, func() time.Time { return now })
	video := domain.ChannelObservation{
		ChannelID: channel.ID, VideoID: "video", URL: "https://example.test/video", Availability: "public",
	}
	first := now
	for look := range 2 {
		changed, err := store.UpsertObservation(t.Context(), video)
		if err != nil || changed != (look == 0) {
			t.Fatalf("look %d: changed=%t err=%v", look, changed, err)
		}
		got, err := store.GetObservation(t.Context(), channel.ID, "video")
		if err != nil || !got.UpdatedAt.Equal(now) || !got.CreatedAt.Equal(first) {
			t.Fatalf("look %d at %s = %+v, %v", look, now, got, err)
		}
		now = now.Add(time.Hour)
	}
}

func TestChannelLedgerSurfacesAClosedDatabase(t *testing.T) {
	t.Parallel()

	now := time.Now()
	store, channel := openChannel(t, func() time.Time { return now })
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	_, addErr := store.AddPendingChannelItems(t.Context(), channel, nil)
	_, openErr := store.ListOpenObservations(t.Context(), channel.ID, now)
	_, countErr := store.CountObservations(t.Context(), channel.ID)
	_, checksErr := store.ListChannelBackfillChecks(t.Context(), channel.ID)
	for name, err := range map[string]error{
		"add": addErr, "open": openErr, "count": countErr, "checks": checksErr,
		"create":     store.CreateChannel(t.Context(), channel),
		"policy":     store.UpdateChannelPolicy(t.Context(), channel),
		"scan":       store.UpdateChannelScan(t.Context(), channel, now),
		"pause":      store.SetChannelPaused(t.Context(), channel.ID, true),
		"next check": store.SetChannelBackfillCheck(t.Context(), channel, "videos", now),
		"reschedule": store.RescheduleJob(t.Context(), "job", now),
	} {
		if err == nil {
			t.Errorf("%s succeeded on a closed database", name)
		}
	}
}
