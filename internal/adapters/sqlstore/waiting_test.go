package sqlstore

import (
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// endNext ends the next job of the queue in a state and returns it.
func endNext(t *testing.T, store *Store, state domain.JobState, kind string) domain.Job {
	t.Helper()
	job := mustLease(t, store, "w")
	job.State, job.ErrorKind = state, kind
	if err := store.Complete(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	return job
}

// wantState checks the state of a job and returns the job.
func wantState(t *testing.T, store *Store, id string, want domain.JobState) domain.Job {
	t.Helper()
	job, err := store.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != want {
		t.Errorf("%s is %s, want %s", job.URL, job.State, want)
	}
	return job
}

// wantWoken adds a login of owner for YouTube and counts the jobs that start again.
func wantWoken(t *testing.T, store *Store, owner domain.Owner, want int) {
	t.Helper()
	if woken, err := store.WakeSessionJobs(t.Context(), domain.Session{Owner: owner, Site: "youtube.com", AgeVerified: true, Member: true}); err != nil || woken != want {
		t.Errorf("woken = %d, %v; want %d", woken, err, want)
	}
}

// TestWaitingJobsOfSeveralUsers: a job that waits for the login of one user must
// not keep the same link from another.
func TestWaitingJobsOfSeveralUsers(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := newSessions(t, &now)
	const link = "https://www.youtube.com/watch?v=a"
	enqueue := func(user int64) domain.Job {
		t.Helper()
		return mustEnqueue(t, store, domain.Job{URL: link, UserID: user, Kind: domain.JobVideo})
	}
	first := enqueue(7)
	endNext(t, store, domain.JobNeedsSession, "")
	if again := enqueue(7); !again.Existing || again.ID != first.ID {
		t.Fatalf("the same user got another job: %+v", again)
	}
	second := enqueue(8)
	if second.Existing || second.ID == first.ID || second.UserID != 8 {
		t.Fatalf("the second user got %+v", second)
	}
	if third := enqueue(9); !third.Existing || third.ID != second.ID {
		t.Errorf("a queued job is shared as before, but the third user got %+v", third)
	}

	// The first user adds a login while the job of the second one is at work.
	wantWoken(t, store, domain.OwnerOf(7), 0) // the link would be archived twice at once
	wantState(t, store, first.ID, domain.JobNeedsSession)
	if err := store.Retry(t.Context(), first.ID, now); !errors.Is(err, domain.ErrJobAlreadyQueued) {
		t.Errorf("retry: %v", err)
	}
	if again := enqueue(7); again.ID != second.ID {
		t.Errorf("sent again: got the waiting job %+v, want the one that runs", again)
	}

	// Both wait now, each for the login of its own user.
	endNext(t, store, domain.JobNeedsSession, "")
	wantWoken(t, store, domain.OwnerOf(8), 1)
	wantState(t, store, first.ID, domain.JobNeedsSession)
	endNext(t, store, domain.JobDone, "")
	wantWoken(t, store, domain.OwnerOf(7), 1)
	endNext(t, store, domain.JobSkipped, "")

	// An older job of a user who waits already is not started a second time.
	waiting := enqueue(7)
	endNext(t, store, domain.JobNeedsSession, "")
	if err := store.Retry(t.Context(), first.ID, now); !errors.Is(err, domain.ErrJobAlreadyQueued) {
		t.Errorf("retry of the older job: %v", err)
	}
	wantState(t, store, waiting.ID, domain.JobNeedsSession)
	if err := store.Retry(t.Context(), second.ID, now); err != nil {
		t.Errorf("retry by the other user: %v", err)
	}
}

func TestWakeAlsoJobsThatWaitForARest(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := newSessions(t, &now)
	put := func(url, kind string) domain.Job {
		t.Helper()
		if _, err := store.Enqueue(t.Context(), domain.Job{URL: url, UserID: 7}); err != nil {
			t.Fatal(err)
		}
		leased, _, err := store.Lease(t.Context(), "w", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		leased.ErrorKind = kind
		if err := store.Defer(t.Context(), leased, now.Add(24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		return leased
	}
	rests := put("https://www.youtube.com/watch?v=a", "session_rests")
	paused := put("https://www.youtube.com/watch?v=b", "bot_check")
	if woken, err := store.WakeSessionJobs(t.Context(), domain.Session{Owner: domain.OwnerOf(7), Site: "youtube.com", AgeVerified: true, Member: true}); err != nil || woken != 1 {
		t.Errorf("woken = %d, %v", woken, err)
	}
	for id, early := range map[string]bool{rests.ID: true, paused.ID: false} {
		if job, err := store.Get(t.Context(), id); err != nil || job.NotBefore.After(now) == early {
			t.Errorf("%s runs at %s, %v", job.URL, job.NotBefore, err)
		}
	}
}

func TestWithdrawConfirmation(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := newSessions(t, &now)
	if err := store.ConfirmVideo(t.Context(), confirmation("v1", domain.ConfirmVideo, "aaaaaaaaaaa")); err != nil {
		t.Fatal(err)
	}
	at := now.Add(time.Hour)
	got, err := store.WithdrawConfirmation(t.Context(), "v1", at)
	if err != nil || got.ID != "v1" || !got.WithdrawnAt.Equal(at) || got.Covers(domain.ConfirmVideo, "youtube.com", "aaaaaaaaaaa") {
		t.Errorf("withdrew %+v, %v", got, err)
	}
	for _, id := range []string{"v1", "unknown", ""} {
		if _, err := store.WithdrawConfirmation(t.Context(), id, at.Add(time.Hour)); !errors.Is(err, domain.ErrConfirmationNotFound) {
			t.Errorf("%q: %v", id, err)
		}
	}
	rules, err := store.MembersRules(t.Context())
	if err != nil || len(rules.Confirmations) != 1 || !rules.Confirmations[0].WithdrawnAt.Equal(at) || rules.Confirmations[0].Statement == "" {
		t.Errorf("the record is not complete: %+v, %v", rules, err)
	}
}
