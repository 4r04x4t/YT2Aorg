package sqlstore

import (
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestLiveSegmentsPersistInOrderAndMarkUploaded(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	job, err := store.Enqueue(t.Context(), domain.Job{
		ID: "live-job", URL: "https://example.test/live", Kind: domain.JobLive,
	})
	if err != nil {
		t.Fatal(err)
	}
	first := domain.LiveSegment{
		JobID: job.ID, Sequence: 1, Name: "live-000001.mp4",
		StartedAt: now, EndedAt: now.Add(30 * time.Minute), Size: 1234,
	}
	second := first
	second.Sequence = 2
	second.Name = "live-000002.mp4"
	second.StartedAt = first.EndedAt
	second.EndedAt = first.EndedAt.Add(30 * time.Minute)
	for _, segment := range []domain.LiveSegment{second, first} {
		if err := store.SaveLiveSegment(t.Context(), segment); err != nil {
			t.Fatal(err)
		}
	}
	segments, err := store.ListLiveSegments(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(segments) != 2 || segments[0].Sequence != 1 || segments[1].Sequence != 2 {
		t.Fatalf("segments = %+v", segments)
	}
	if err := store.MarkLiveSegmentUploaded(t.Context(), job.ID, 1, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	uploaded, err := store.GetLiveSegment(t.Context(), job.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if uploaded.UploadedAt.IsZero() || uploaded.UploadedAt != now.Add(time.Hour) {
		t.Fatalf("uploaded = %+v", uploaded)
	}
	next, err := store.NextLiveSegmentSequence(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if next != 2 {
		t.Fatalf("next sequence = %d, want 2", next)
	}
}

func TestUploadedLiveSegmentIsImmutable(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	job, err := store.Enqueue(t.Context(), domain.Job{
		ID: "live-job", URL: "https://example.test/live", Kind: domain.JobLive,
	})
	if err != nil {
		t.Fatal(err)
	}
	original := domain.LiveSegment{
		JobID: job.ID, Sequence: 1, Name: "live-000001.mp4",
		StartedAt: now, EndedAt: now.Add(30 * time.Minute), Size: 1234,
	}
	if err := store.SaveLiveSegment(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkLiveSegmentUploaded(t.Context(), job.ID, 1, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	duplicate := original
	duplicate.Size = 9999
	duplicate.Name = "different.mp4"
	if err := store.SaveLiveSegment(t.Context(), duplicate); err != nil {
		t.Fatal(err)
	}
	unchanged, err := store.GetLiveSegment(t.Context(), job.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Size != 1234 || unchanged.UploadedAt.IsZero() {
		t.Fatalf("uploaded segment changed: %+v", unchanged)
	}
}

func TestJobKindsAndLiveCoverage(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	ordinary, err := store.Enqueue(t.Context(), domain.Job{URL: "https://example.test/video"})
	if err != nil {
		t.Fatal(err)
	}
	if ordinary.Kind != domain.JobVideo {
		t.Fatalf("default kind = %q", ordinary.Kind)
	}
	if _, err := store.Enqueue(t.Context(), domain.Job{
		URL: "https://example.test/invalid-kind", Kind: domain.JobKind("unknown"),
	}); err == nil {
		t.Fatal("invalid job kind accepted")
	}
	live, err := store.Enqueue(t.Context(), domain.Job{
		URL: "https://example.test/live", Kind: domain.JobLive,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(t.Context(), live.ID)
	if err != nil || got.Kind != domain.JobLive {
		t.Fatalf("live job = %+v %v", got, err)
	}
	if err := store.Cancel(t.Context(), ordinary.ID); err != nil {
		t.Fatal(err)
	}
	leased, ok, err := store.Lease(t.Context(), "worker", time.Minute)
	if err != nil || !ok || leased.ID != live.ID {
		t.Fatalf("lease live = %+v %t %v", leased, ok, err)
	}
	leased.State = domain.JobDownloading
	leased.LiveFromStart = true
	leased.FirstCapturedAt = time.Now().UTC()
	if err := store.Update(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
	updated, err := store.Get(t.Context(), live.ID)
	if err != nil || !updated.LiveFromStart || updated.FirstCapturedAt.IsZero() {
		t.Fatalf("live coverage = %+v %v", updated, err)
	}
}

func TestLiveSegmentErrors(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	live, err := store.Enqueue(t.Context(), domain.Job{
		URL: "https://example.test/live", Kind: domain.JobLive,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveLiveSegment(t.Context(), domain.LiveSegment{
		JobID: live.ID, Sequence: 1, Name: "seg.mp4",
	}); err == nil {
		t.Fatal("segment with no times accepted")
	}
	if err := store.MarkLiveSegmentUploaded(t.Context(), live.ID, 99, time.Now()); err == nil {
		t.Fatal("missing segment marked uploaded")
	}
	next, err := store.NextLiveSegmentSequence(t.Context(), "missing")
	if err != nil || next != 1 {
		t.Fatalf("missing next sequence = %d err=%v", next, err)
	}
	unknown := domain.LiveSegment{
		JobID: "missing", Sequence: 1, Name: "seg.mp4",
		StartedAt: time.Now(), EndedAt: time.Now().Add(time.Minute),
	}
	if err := store.SaveLiveSegment(t.Context(), unknown); err == nil {
		t.Fatal("segment for missing job accepted")
	}
	if _, err := store.GetLiveSegment(t.Context(), live.ID, 99); err == nil {
		t.Fatal("missing segment returned")
	}
}

func TestLiveSegmentStoreClosedErrors(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	segment := domain.LiveSegment{
		JobID: "job", Sequence: 1, Name: "seg.mp4",
		StartedAt: time.Now(), EndedAt: time.Now().Add(time.Minute),
	}
	operations := []func() error{
		func() error { return store.SaveLiveSegment(t.Context(), segment) },
		func() error { _, err := store.GetLiveSegment(t.Context(), "job", 1); return err },
		func() error { _, err := store.ListLiveSegments(t.Context(), "job"); return err },
		func() error { return store.MarkLiveSegmentUploaded(t.Context(), "job", 1, time.Now()) },
		func() error { _, err := store.NextLiveSegmentSequence(t.Context(), "job"); return err },
	}
	for i, operation := range operations {
		if err := operation(); err == nil {
			t.Errorf("closed operation %d succeeded", i)
		}
	}
}
