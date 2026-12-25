package sqlstore

import (
	"reflect"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// A job keeps everything on its way into another queue: its record of the
// upload is worth nothing without the state, and the times decide its place.
func TestImportKeepsTheJobAsItIs(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, time.December, 23, 18, 0, 0, 0, time.UTC)
	job := domain.Job{
		ID: "job-1", URL: "https://videos.example/1", Kind: domain.JobVideo, State: domain.JobBlocked, Attempts: 3,
		NotBefore: at.Add(time.Hour), LeaseOwner: "worker", LeaseExpires: at.Add(time.Minute), Identifier: "site-1",
		ItemURL: "https://archive.org/details/site-1", ErrorKind: "bot_check", ErrorMessage: "wait", UserID: 7, ChatID: 8,
		MessageID: 9, CreatedAt: at, UpdatedAt: at.Add(2 * time.Minute), StartedAt: at.Add(time.Second), FinishedAt: at.Add(time.Minute),
		Options: domain.JobOptions{Collection: "mine", Upload: &domain.UploadJournal{Identifier: "site-1", Files: []domain.SentFile{{Name: "a", Size: 1, MD5: "x", At: at}}}},
	}
	store := openTestStore(t, time.Now)
	if err := store.Import(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(t.Context(), job.ID); err != nil || !reflect.DeepEqual(got, job) {
		t.Fatalf("job = %+v, %v\nwant  %+v", got, err, job)
	}
	job.State, job.ErrorKind, job.Options.Collection, job.UpdatedAt = domain.JobDone, "", "other", at.Add(time.Hour)
	if err := store.Import(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(t.Context(), job.ID); err != nil || !reflect.DeepEqual(got, job) {
		t.Errorf("job = %+v, %v after the second import\nwant  %+v", got, err, job)
	}
}

// One video never has two unfinished jobs.
func TestImportRefusesASecondUnfinishedJob(t *testing.T) {
	t.Parallel()
	store := openTestStore(t, time.Now)
	const url = "https://videos.example/1"
	if _, err := store.Enqueue(t.Context(), domain.Job{URL: url}); err != nil {
		t.Fatal(err)
	}
	if err := store.Import(t.Context(), domain.Job{ID: "other", URL: url, Kind: domain.JobVideo, State: domain.JobQueued}); err == nil {
		t.Error("two unfinished jobs for the same video")
	}
}
