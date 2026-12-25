package sqlstore

import (
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestSitePausesListsWhatStillLasts(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 23, 14, 1, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	for site, until := range map[string]time.Time{
		"youtube.com": now.Add(2 * time.Hour), "vimeo.com": now.Add(time.Hour), "ended.example": now,
	} {
		if err := store.PauseSite(t.Context(), site, until); err != nil {
			t.Fatal(err)
		}
	}
	want := []domain.SitePause{
		{Site: "vimeo.com", Until: now.Add(time.Hour), Since: now}, {Site: "youtube.com", Until: now.Add(2 * time.Hour), Since: now},
	}
	if got, err := store.SitePauses(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("SitePauses() = %+v, %v; want %+v", got, err, want)
	}
}

// The end of a pause is told once, however many workers and servers notice it,
// and also when the server was off at that moment.
func TestEndSitePauseSucceedsOnce(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, time.December, 23, 14, 1, 0, 0, time.UTC)
	var mu sync.Mutex
	now := start
	store := openTestStore(t, func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	})
	until := start.Add(2 * time.Hour)
	if err := store.PauseSite(t.Context(), "youtube.com", until); err != nil {
		t.Fatal(err)
	}
	if _, ended, err := store.EndSitePause(t.Context(), "youtube.com"); err != nil || ended {
		t.Fatalf("a pause that lasts was ended: %v", err)
	}
	mu.Lock()
	now = until
	mu.Unlock()

	results := make(chan bool, 8)
	for range cap(results) {
		go func() {
			pause, ended, err := store.EndSitePause(t.Context(), "youtube.com")
			if err != nil || ended && pause != (domain.SitePause{Site: "youtube.com", Until: until}) {
				t.Errorf("EndSitePause() = %+v, %v", pause, err)
			}
			results <- ended
		}()
	}
	ends := 0
	for range cap(results) {
		if <-results {
			ends++
		}
	}
	if ends != 1 {
		t.Errorf("the pause ended %d times", ends)
	}
	if _, ended, err := store.EndSitePause(t.Context(), "never.example"); err != nil || ended {
		t.Errorf("a site that was never paused: %t, %v", ended, err)
	}
}

func TestSitePausesReportTrouble(t *testing.T) {
	t.Parallel()
	store := openTestStore(t, time.Now)
	if _, err := store.db.ExecContext(t.Context(), `INSERT INTO site_cooldowns(site, not_before, updated_at)
		VALUES ('odd.example', '9999-12-31', '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SitePauses(t.Context()); err == nil {
		t.Error("an unreadable time gives no error")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SitePauses(t.Context()); err == nil {
		t.Error("SitePauses() of a closed store gives no error")
	}
	if _, _, err := store.EndSitePause(t.Context(), "x"); err == nil {
		t.Error("EndSitePause() of a closed store gives no error")
	}
}

func TestPauseMarkBelongsToOnePause(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 23, 14, 1, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	const site = "youtube.com"
	want := func(want bool) {
		t.Helper()
		if told, err := store.PauseTold(t.Context(), site); err != nil || told != want {
			t.Errorf("PauseTold() = %t, %v; want %t", told, err, want)
		}
	}
	pause := func(length time.Duration) {
		t.Helper()
		if err := store.PauseSite(t.Context(), site, now.Add(length)); err != nil {
			t.Fatal(err)
		}
	}
	want(false)
	pause(time.Hour)
	want(false)
	if err := store.MarkPauseTold(t.Context(), site); err != nil {
		t.Fatal(err)
	}
	want(true)
	now = now.Add(time.Minute)
	pause(time.Minute) // a shorter one changes nothing
	want(true)
	pause(2 * time.Hour)
	want(false)
	if pauses, err := store.SitePauses(t.Context()); err != nil || len(pauses) != 1 || !pauses[0].Until.Equal(now.Add(2*time.Hour)) {
		t.Errorf("pauses = %v, %v", pauses, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PauseTold(t.Context(), site); err == nil {
		t.Error("PauseTold() of a closed store gives no error")
	}
	if err := store.MarkPauseTold(t.Context(), site); err == nil {
		t.Error("MarkPauseTold() of a closed store gives no error")
	}
}
