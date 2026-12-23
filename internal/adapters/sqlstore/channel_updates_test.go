package sqlstore

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func openChannel(t *testing.T, now func() time.Time) (*Store, domain.Channel) {
	t.Helper()
	store := openTestStore(t, now)
	if err := store.CreateChannel(t.Context(), testChannel(now())); err != nil {
		t.Fatal(err)
	}
	return store, mustChannel(t, store)
}

func mustChannel(t *testing.T, store *Store) domain.Channel {
	t.Helper()
	channel, err := store.GetChannel(t.Context(), "UC0000000000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	return channel
}

func TestCreateChannelKeepsAnExistingRow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, before := openChannel(t, func() time.Time { return now })
	now = now.Add(time.Hour)
	other := testChannel(now)
	other.UserID, other.Collection, other.FeedETag, other.DailyVideoCount = 2, "other", "", 0
	if err := store.CreateChannel(t.Context(), other); !errors.Is(err, ports.ErrChannelExists) {
		t.Fatalf("second registration = %v", err)
	}
	if after := mustChannel(t, store); !reflect.DeepEqual(after, before) {
		t.Fatalf("row changed:\n%+v\n%+v", before, after)
	}
	if err := store.CreateChannel(t.Context(), domain.Channel{}); err == nil {
		t.Fatal("empty channel accepted")
	}
}

// A command and a scan read the same row and then write in either order. Both
// changes must be there afterwards.
func TestChannelCommandsAndScansKeepEachOthersColumns(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	command := func(store *Store, stale domain.Channel) error {
		stale.Collection, stale.Auto, stale.Paused = "science", false, true
		stale.Options = domain.ChannelOptions{Interval: time.Hour, Sections: []string{"videos"}}
		stale.NextCheck = now.Add(time.Hour)
		return store.UpdateChannelPolicy(t.Context(), stale)
	}
	scan := func(store *Store, stale domain.Channel) error {
		seen := stale.NextCheck
		stale.FeedETag, stale.FeedLastModified, stale.LastChecked = `"new"`, "new-date", now
		stale.DailyDate, stale.DailyVideoCount, stale.DailyByteCount = "2026-12-11", 7, 70
		stale.NextCheck = now.Add(15 * time.Minute)
		return errors.Join(
			store.SetChannelBackfillCheck(t.Context(), stale, "videos", now),
			store.UpdateChannelScan(t.Context(), stale, seen))
	}
	for name, order := range map[string][]func(*Store, domain.Channel) error{
		"command last": {scan, command}, "scan last": {command, scan},
	} {
		t.Run(name, func(t *testing.T) {
			store, want := openChannel(t, func() time.Time { return now.Add(-time.Hour) })
			stale := want
			for _, write := range order {
				if err := write(store, stale); err != nil {
					t.Fatal(err)
				}
			}
			want.Collection, want.Auto, want.Paused = "science", false, true
			want.Options = domain.ChannelOptions{Interval: time.Hour, Sections: []string{"videos"}}
			want.NextCheck, want.LastChecked = now.Add(time.Hour), now
			want.FeedETag, want.FeedLastModified, want.DailyDate = `"new"`, "new-date", "2026-12-11"
			want.DailyVideoCount, want.DailyByteCount = 7, 70
			got := mustChannel(t, store)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("one side undid the other:\n got %+v\nwant %+v", got, want)
			}
			checks, err := store.ListChannelBackfillChecks(t.Context(), got.ID)
			if err != nil || !checks["videos"].Equal(now) {
				t.Errorf("backfill progress = %v, %v", checks, err)
			}
		})
	}
}

func TestSetChannelPausedChangesNothingElse(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, want := openChannel(t, func() time.Time { return now })
	if err := store.SetChannelPaused(t.Context(), want.ID, true); err != nil {
		t.Fatal(err)
	}
	want.Paused = true
	if got := mustChannel(t, store); !reflect.DeepEqual(got, want) {
		t.Fatalf("paused channel:\n%+v\n%+v", got, want)
	}
}

func TestScopedUpdatesNeverRestoreARemovedChannel(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, stale := openChannel(t, func() time.Time { return now })
	if err := store.DeleteChannel(t.Context(), stale.ID); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"policy":   store.UpdateChannelPolicy(t.Context(), stale),
		"scan":     store.UpdateChannelScan(t.Context(), stale, stale.NextCheck),
		"pause":    store.SetChannelPaused(t.Context(), stale.ID, true),
		"backfill": store.SetChannelBackfillCheck(t.Context(), stale, "videos", now),
	} {
		if !errors.Is(err, domain.ErrChannelNotFound) {
			t.Errorf("%s update of a removed channel = %v", name, err)
		}
	}
	if _, err := store.ListChannelBackfillChecks(t.Context(), stale.ID); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Errorf("backfill checks of a removed channel = %v", err)
	}

	// The same address registered again is another channel to the old scan.
	now = now.Add(time.Minute)
	if err := store.CreateChannel(t.Context(), testChannel(now)); err != nil {
		t.Fatal(err)
	}
	_, addErr := store.AddPendingChannelItems(t.Context(), stale, []ports.ChannelFeedItem{{ID: "old", URL: "old"}})
	_, lookErr := store.UpsertChannelObservation(t.Context(), stale, domain.ChannelObservation{VideoID: "old", URL: "old"})
	for name, err := range map[string]error{
		"scan":     store.UpdateChannelScan(t.Context(), stale, stale.NextCheck),
		"backfill": store.SetChannelBackfillCheck(t.Context(), stale, "videos", now),
		"videos":   addErr,
		"look":     lookErr,
	} {
		if !errors.Is(err, domain.ErrChannelNotFound) {
			t.Errorf("stale %s was written to a new registration: %v", name, err)
		}
	}
	counts, err := store.CountObservations(t.Context(), stale.ID)
	checks, checksErr := store.ListChannelBackfillChecks(t.Context(), stale.ID)
	if err := errors.Join(err, checksErr); err != nil || len(counts) != 0 || len(checks) != 0 {
		t.Fatalf("the new registration holds %v and %v, %v", counts, checks, err)
	}
	if _, err := store.UpsertChannelObservation(t.Context(), mustChannel(t, store),
		domain.ChannelObservation{VideoID: "new", URL: "new"}); err != nil {
		t.Fatalf("its own scan = %v", err)
	}
	invalid := stale
	invalid.Collection = " "
	if err := store.UpdateChannelPolicy(t.Context(), invalid); err == nil || errors.Is(err, domain.ErrChannelNotFound) {
		t.Fatalf("empty collection = %v", err)
	}
}

func TestBackfillChecksLiveInTheOptions(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, channel := openChannel(t, func() time.Time { return now })
	// A row written by an older version has no progress and stays readable.
	checks, err := store.ListChannelBackfillChecks(t.Context(), channel.ID)
	if err != nil || len(checks) != 0 {
		t.Fatalf("fresh checks = %v, %v", checks, err)
	}
	for section, next := range map[string]time.Time{"videos": now, "retry:shorts": now.Add(time.Hour)} {
		if err := store.SetChannelBackfillCheck(t.Context(), channel, section, next); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetChannelBackfillCheck(t.Context(), channel, "videos", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	checks, err = store.ListChannelBackfillChecks(t.Context(), channel.ID)
	if err != nil || len(checks) != 2 || !checks["videos"].Equal(now.Add(time.Minute)) ||
		!checks["retry:shorts"].Equal(now.Add(time.Hour)) {
		t.Fatalf("checks = %v, %v", checks, err)
	}
	if got := mustChannel(t, store); !reflect.DeepEqual(got.Options, channel.Options) {
		t.Fatalf("progress changed the policy: %+v", got.Options)
	}
}

func TestBackfillChecksRejectInvalidValues(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store, channel := openChannel(t, func() time.Time { return now })
	for _, invalid := range []struct {
		section string
		next    time.Time
	}{{"", now}, {"videos", time.Time{}}} {
		if err := store.SetChannelBackfillCheck(t.Context(), channel, invalid.section, invalid.next); err == nil {
			t.Errorf("invalid check %+v accepted", invalid)
		}
	}
	for _, corrupt := range []string{`{`, `{"backfill_checks":{"videos":"soon"}}`} {
		if _, err := store.db.ExecContext(t.Context(), `UPDATE channels SET options = ?`, corrupt); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ListChannelBackfillChecks(t.Context(), channel.ID); err == nil {
			t.Errorf("corrupt options %s decoded", corrupt)
		}
	}
}

func TestRescheduleJobMovesOnlyWaitingJobs(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	job, err := store.Enqueue(t.Context(), domain.Job{
		URL: "https://example.test/live", Kind: domain.JobLive, NotBefore: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RescheduleJob(t.Context(), job.ID, now); err != nil {
		t.Fatal(err)
	}
	leased, ok, err := store.Lease(t.Context(), "worker", time.Minute)
	if err != nil || !ok || leased.ID != job.ID {
		t.Fatalf("moved job was not leased: %+v %t %v", leased, ok, err)
	}
	for range 2 { // running, then waiting after a failed attempt
		before, err := store.Get(t.Context(), job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.RescheduleJob(t.Context(), job.ID, now.Add(24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		after, err := store.Get(t.Context(), job.ID)
		if err != nil || !after.NotBefore.Equal(before.NotBefore) {
			t.Fatalf("%s job moved to %s: %v", after.State, after.NotBefore, err)
		}
		if after.State == domain.JobLeased {
			if err := store.Fail(t.Context(), leased, now.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
	}
}
