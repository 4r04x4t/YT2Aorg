package app

import (
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// checkedByTheSite puts a job back into the queue after a bot check.
func checkedByTheSite(t *testing.T, store ports.JobStore, url, kind string, until time.Time) string {
	t.Helper()
	id := mustDispatchEnqueue(t, store, domain.Job{URL: url}).ID
	job, _, err := store.Lease(t.Context(), "w", time.Hour)
	wantErr(t, "lease", err, nil)
	wantEqual(t, "leased job", job.ID, id)
	job.ErrorKind = kind
	wantErr(t, "put back", store.Fail(t.Context(), job, until), nil)
	return id
}

func siteDesk(t *testing.T) (*SiteDesk, ports.JobStore, *accessClock) {
	t.Helper()
	intake, _, clock := testIntake(t)
	store, ok := intake.Store.(ports.SiteResumeStore)
	if !ok {
		t.Fatal("the store keeps no pauses")
	}
	return &SiteDesk{Store: store, Cooldown: &SiteCooldown{}, Now: clock.now}, intake.Store, clock
}

func TestSitePauseEndsEarly(t *testing.T) {
	t.Parallel()

	desk, store, clock := siteDesk(t)
	var told []string
	desk.OnResume = func(jobs []string) { told = append(told, jobs...) }
	later := clock.now().Add(2 * time.Hour)
	checked := checkedByTheSite(t, store, link(1), "bot_check", later)
	elsewhere := checkedByTheSite(t, store, "https://vimeo.com/1", "bot_check", later)
	stream := checkedByTheSite(t, store, link(2), streamNotStartedKind, later)
	dispatcher := &Dispatcher{Store: store, Cooldown: desk.Cooldown, Now: clock.now}
	dispatcher.pauseSite(t.Context(), link(1), later)
	dispatcher.pauseSite(t.Context(), "https://vimeo.com/1", later)

	pauses, err := desk.paused(t.Context())
	wantErr(t, "paused sites", err, nil)
	if len(pauses) != 2 || pauses[0].Site != "vimeo.com" || pauses[1].Site != "youtube.com" || !pauses[1].Until.Equal(later) {
		t.Fatalf("pauses = %+v", pauses)
	}
	for _, actor := range []Actor{{}, testUser(t, 1, false)} {
		if _, err := desk.Resume(t.Context(), actor, "youtube.com"); err == nil {
			t.Error("a pause is ended by somebody who is no administrator")
		}
	}
	for _, wrong := range []string{"", "a b", "https://youtube.com/", "youtube.com:80"} {
		wantErr(t, "name "+wrong, second(desk.Resume(t.Context(), LocalAdmin(), wrong)), ErrSite)
	}
	// The page knows the host of a job and not the site it belongs to.
	count, err := desk.Resume(t.Context(), LocalAdmin(), "www.youtube.com")
	wantErr(t, "resume", err, nil)
	wantEqual(t, "jobs that go on", count, 1)
	wantEqual(t, "reported jobs", len(told) == 1 && told[0] == checked, true)
	for id, waits := range map[string]bool{checked: false, elsewhere: true, stream: true} {
		job, err := store.Get(t.Context(), id)
		wantErr(t, "get", err, nil)
		wantEqual(t, job.URL+" waits", job.NotBefore.After(clock.now()), waits)
	}
	for url, want := range map[string]bool{link(1): false, "https://vimeo.com/1": true} {
		until, paused, err := dispatcher.durablePausedUntil(t.Context(), url)
		wantErr(t, "pause of "+url, err, nil)
		wantEqual(t, url+" is paused", paused && until.After(clock.now()), want)
	}
}

func TestNewCookiesEndAnOlderPause(t *testing.T) {
	t.Parallel()

	desk, store, clock := siteDesk(t)
	until := clock.now().Add(6 * time.Hour)
	(&Dispatcher{Store: store, Now: clock.now}).pauseSite(t.Context(), link(1), until)
	checkedByTheSite(t, store, link(1), "bot_check", until)
	marks, ok := store.(ports.PauseMarkStore)
	wantEqual(t, "the store notes who was told", ok, true)
	// That the users know about the pause must not make it look younger.
	wantErr(t, "mark", marks.MarkPauseTold(t.Context(), "youtube.com"), nil)
	told, err := marks.PauseTold(t.Context(), "youtube.com")
	wantErr(t, "told", err, nil)
	wantEqual(t, "told", told, true)
	left := func() int {
		t.Helper()
		pauses, err := desk.paused(t.Context())
		wantErr(t, "paused sites", err, nil)
		return len(pauses)
	}
	wantErr(t, "older cookies", desk.ResumeAfterChange(t.Context(), clock.now().Add(-time.Hour)), nil)
	wantEqual(t, "pauses with the cookies that were refused", left(), 1)
	wantErr(t, "newer cookies", desk.ResumeAfterChange(t.Context(), clock.now().Add(time.Hour)), nil)
	wantEqual(t, "pauses with new cookies", left(), 0)
	job, _, err := store.Lease(t.Context(), "w", time.Hour)
	wantErr(t, "lease", err, nil)
	wantEqual(t, "the job runs", job.URL, link(1))
}

// Whoever was told that the queue is paused also hears that it goes on, and about the
// next pause, even when that one ends earlier.
func TestEarlyEndOfAPauseIsTold(t *testing.T) {
	t.Parallel()

	desk, store, clock := siteDesk(t)
	chat := &chatNotifier{}
	notices := &PauseNotices{Jobs: store, Notifier: chat, Now: clock.now}
	desk.Notices = notices
	mustDispatchEnqueue(t, store, domain.Job{URL: link(1), UserID: 1, ChatID: 1})
	pause := func(length time.Duration) {
		until := clock.now().Add(length)
		(&Dispatcher{Store: store, Now: clock.now}).pauseSite(t.Context(), link(1), until)
		notices.paused(t.Context(), "youtube.com", until)
	}
	told := func(want ...string) {
		t.Helper()
		chats := chat.takeChats()
		if len(chats) != len(want) {
			t.Fatalf("messages = %q, want %q", chats, want)
		}
		for at, text := range chats {
			wantEqual(t, text, strings.Contains(text, want[at]), true)
		}
	}
	clock.at.Add(int64(time.Minute))
	pause(6 * time.Hour)
	told("paused")
	_, err := desk.Resume(t.Context(), LocalAdmin(), "youtube.com")
	wantErr(t, "resume", err, nil)
	told() // the site has not answered yet
	clock.at.Add(int64(time.Minute))
	notices.resumed(t.Context(), "youtube.com")
	told("resumed")
	pause(time.Hour)
	told("paused")
}
