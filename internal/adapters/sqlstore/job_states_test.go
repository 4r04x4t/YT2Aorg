package sqlstore

import (
	"maps"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestJobStates(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	store := newSessions(t, &now)
	const twice, once = "https://a.example/twice", "https://a.example/once"
	first := mustEnqueue(t, store, domain.Job{URL: twice, Kind: domain.JobVideo})
	if err := store.Cancel(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	mustEnqueue(t, store, domain.Job{URL: twice, Kind: domain.JobVideo})
	mustEnqueue(t, store, domain.Job{URL: once, Kind: domain.JobVideo})
	want := map[string]domain.JobState{twice: domain.JobQueued}
	if got, err := store.JobStates(t.Context(), []string{twice, "https://a.example/none"}); err != nil || !maps.Equal(got, want) {
		t.Errorf("states = %v, %v; want %v", got, err, want)
	}
	if got, err := store.JobStates(t.Context(), nil); err != nil || len(got) != 0 {
		t.Errorf("no links: %v, %v", got, err)
	}
}
