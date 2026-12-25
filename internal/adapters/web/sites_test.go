package web

import (
	"net/http"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// A bot check is the first trouble of many rented servers. The page tells about
// the pause and can end it.
func TestPausedSite(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.freeze()
	until := f.now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	if err := f.store.PauseSite(t.Context(), "youtube.com", until); err != nil {
		t.Fatal(err)
	}
	job := f.addJob(userID, "https://www.youtube.com/watch?v=aaaaaaaaaaa", domain.JobLeased)
	job.ErrorKind = "bot_check"
	if err := f.store.Fail(t.Context(), job, until); err != nil {
		t.Fatal(err)
	}
	admin, user := f.login(adminID), f.login(userID)
	shows(t, "overview", admin.get("/api/v1/overview", nil), map[string]any{
		"notices.0.code": "site_paused", "notices.0.severity": "warning",
		"notices.0.params.site": "youtube.com", "notices.0.params.time": until.Format(time.RFC3339),
	})
	var overview overviewView
	user.get("/api/v1/overview", &overview)
	// The pause holds up a job of this user, but none of the other one.
	if len(overview.Notices) != 1 || overview.Notices[0].Code != "site_paused" {
		t.Errorf("notices for a user = %+v", overview.Notices)
	}
	f.login(otherID).get("/api/v1/overview", &overview)
	wantEqual(t, "notices for a user without such a job", len(overview.Notices), 0)
	shows(t, "job", user.get("/api/v1/jobs/"+job.ID, nil), map[string]any{
		"next_run_at": until.Format(time.RFC3339), "problem.key": "bot_check", "problem.continues": true,
	})

	const resume = "/api/v1/sites/resume"
	user.refused("POST", resume, body{"site": "www.youtube.com"}, http.StatusForbidden, "admin_only")
	for _, wrong := range []string{"", "https://www.youtube.com/", "a b"} {
		admin.refused("POST", resume, body{"site": wrong}, http.StatusBadRequest, "bad_request")
	}
	shows(t, "resume", admin.call("POST", resume, body{"site": "www.youtube.com"}, http.StatusOK, nil), map[string]any{"jobs": 1})
	admin.get("/api/v1/overview", &overview)
	wantEqual(t, "notices afterwards", len(overview.Notices), 0)
	shows(t, "job afterwards", user.get("/api/v1/jobs/"+job.ID, nil), map[string]any{"next_run_at": nil})
}
