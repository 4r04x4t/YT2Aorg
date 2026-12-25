package web

import (
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// "Handled" must not hide a job that has stopped.
func TestVideosOfAChannelTellWhatBecameOfThem(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		seen string
		job  domain.JobState
		want string
	}{
		{"public", "", "public"}, {"public", domain.JobBlocked, "stopped"}, {"public", domain.JobFailed, "stopped"},
		{"login", domain.JobNeedsSession, "stopped"}, {"public", domain.JobQueued, "queued"}, {"unlisted", domain.JobUploading, "queued"},
		{"public", domain.JobDone, "archived"}, {"public", domain.JobSkipped, "public"}, {"pending", domain.JobBlocked, "pending"},
		{"subscriber_only", domain.JobBlocked, "members_only"},
	} {
		if got := observedState(domain.ChannelObservation{Availability: tt.seen, Job: tt.job}); got != tt.want {
			t.Errorf("%s with a job that is %q: %s, want %s", tt.seen, tt.job, got, tt.want)
		}
	}
}

func TestRefusedChannelOfAPausedSiteNamesTheTime(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, 12, 24, 8, 32, 0, 0, time.UTC)
	f := newFixture(t)
	view := f.server.refusedView(app.LocalAdmin(), app.RefusedLink{Text: "https://www.youtube.com/@a", Code: app.RefusedSitePaused, Site: "youtube.com", Until: until})
	if at, ok := view.Params["until"].(*time.Time); view.Code != "site_paused" || view.Params["site"] != "youtube.com" || !ok || !at.Equal(until) {
		t.Errorf("view = %+v", view)
	}
}
