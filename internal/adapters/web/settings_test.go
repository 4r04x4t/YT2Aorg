package web

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

var markerKeys = body{"access_key": " " + markerAccess + " ", "secret_key": markerSecret}

func TestKeysGoInAndNeverComeOut(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.hold.set(app.ProblemArchiveKeys)
	b := f.login(adminID)
	shows(t, "before", b.get(keysPath, nil), body{"state": "missing", "source": nil, "path": "/var/lib/yt2aorg/ia.ini"})
	shows(t, "after", b.call("PUT", keysPath, markerKeys, http.StatusOK, nil), body{"state": "accepted", "source": "file"})
	wantEqual(t, "stored key", f.vault.access, markerAccess)
	wantEqual(t, "hold", f.hold.State(), "")
	f.hold.set(app.ProblemArchiveKeys)
	shows(t, "during a hold", b.get(keysPath, nil), body{"state": "rejected"})
}

func TestKeysThatCannotBeUsed(t *testing.T) {
	t.Parallel()

	put := func(t *testing.T, vault *fakeVault, status int, code string) (*fixture, errorView) {
		t.Helper()
		f := newFixture(t, func(f *fixture, deps *Deps) { f.vault, deps.Keys.Vault = vault, vault })
		return f, f.login(adminID).refused("PUT", keysPath, markerKeys, status, code)
	}
	t.Run("rejected", func(t *testing.T) {
		t.Parallel()
		f, _ := put(t, &fakeVault{checkErr: domain.ErrArchiveKeys}, http.StatusUnprocessableEntity, "keys_rejected")
		wantEqual(t, "stored key", f.vault.access, "")
	})
	t.Run("not saved", func(t *testing.T) {
		t.Parallel()
		_, failure := put(t, &fakeVault{saveErr: errors.New("read-only file system")}, http.StatusInternalServerError, "keys_not_saved")
		wantEqual(t, "path", failure.Params["path"], any("/var/lib/yt2aorg/ia.ini"))
		wantEqual(t, "command", failure.Params["command"], any("yt2aorg setup --skip-tools"))
	})
	t.Run("environment", func(t *testing.T) {
		t.Parallel()
		f, _ := put(t, &fakeVault{environment: true}, http.StatusConflict, "keys_environment")
		shows(t, "state", f.login(adminID).get(keysPath, nil), body{"source": "environment", "path": nil})
	})
}

func TestKeysDuringAnOutage(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.vault.checkErr = errMarker
	shows(t, "outage", f.login(adminID).call("PUT", keysPath, markerKeys, http.StatusOK, nil), body{"state": "unknown"})
	wantEqual(t, "stored key", f.vault.access, markerAccess)
}

func TestFormOfTheKeys(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	b := f.login(adminID)
	for _, test := range []struct{ access, secret, code, field string }{
		{"", markerSecret, "keys_required", "access_key"},
		{markerAccess, "  ", "keys_required", "secret_key"},
		{"two words", markerSecret, "keys_format", "access_key"},
		{markerAccess, "line\nsecret = other", "keys_format", "secret_key"},
		{"[s3]aaaaaaa", markerSecret, "keys_format", "access_key"},
		{"short", markerSecret, "keys_format", "access_key"},
	} {
		failure := b.refused("PUT", keysPath, body{"access_key": test.access, "secret_key": test.secret}, 422, test.code)
		wantEqual(t, "field", text(failure.Field), test.field)
	}
	wantEqual(t, "questions to archive.org", f.vault.checks, 0)
}

func TestKeysAreNotTriedTooOften(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	b := f.login(adminID)
	for range 10 {
		b.call("PUT", keysPath, markerKeys, http.StatusOK, nil)
	}
	b.refused("PUT", keysPath, markerKeys, http.StatusTooManyRequests, "rate_limited")
	f.advance(10 * time.Minute)
	b.call("PUT", keysPath, markerKeys, http.StatusOK, nil)
}

func TestSetupPage(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.vault.access = markerAccess
	b := f.login(adminID)
	var setup setupView
	b.get("/api/v1/setup", &setup)
	if !setup.Ready || len(setup.Items) != 5 || setup.Items[0].State != "ready" {
		t.Fatalf("setup = %+v", setup)
	}
	f.mu.Lock()
	f.missing[app.PartFFmpeg] = true
	f.mu.Unlock()
	b.get("/api/v1/setup", &setup)
	if !setup.Ready {
		t.Error("reading the page checks again")
	}
	b.call("POST", "/api/v1/setup/check", nil, http.StatusOK, &setup)
	if setup.Ready || setup.Items[3].State != "missing" || len(setup.Items[3].Commands) != 1 || setup.Items[3].Detail != nil {
		t.Errorf("after the check = %+v", setup)
	}
	f.hold.set(app.ProblemArchiveKeys)
	b.get("/api/v1/setup", &setup)
	if setup.Items[0].State != "rejected" {
		t.Errorf("rejected keys = %+v", setup.Items[0])
	}
}

func TestOverview(t *testing.T) {
	t.Parallel()

	f := newFixture(t, func(_ *fixture, deps *Deps) { deps.View.Disk = nil })
	f.addJob(otherID, watch("a"), domain.JobDownloading)
	f.addJob(otherID, watch("b"), domain.JobBlocked)
	f.addJob(userID, watch("c"), domain.JobDone)
	var view overviewView
	shows(t, "for a user", f.login(userID).get("/api/v1/overview", &view), body{
		"counts": nil, "disk": nil, "data_cap": nil, "recent.0.state": "done", "server.workers.video.busy": 1,
	})
	wantEqual(t, "notices for a user", len(view.Notices), 0)
	wantEqual(t, "foreign running jobs", len(view.Running), 0)
	admin := f.login(adminID)
	shows(t, "for an administrator", admin.get("/api/v1/overview", nil), body{
		"counts.active": 1, "counts.blocked": 1, "running.0.state": "downloading", "notices.0.code": "blocked", "notices.0.count": 1,
	})
	f.hold.set(app.ProblemCookiesFile)
	shows(t, "during a hold", admin.get("/api/v1/overview", nil), body{
		"server.queue": "held", "server.hold": "cookies_file", "notices.0.code": "cookies_file",
	})
}

func TestOverviewNotices(t *testing.T) {
	t.Parallel()

	until := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	notice := newNoticeView(app.Notice{Code: app.NoticeCapNear, Severity: app.SeverityWarning, Until: until})
	if at, ok := notice.Params["time"].(*time.Time); !ok || !at.Equal(until) || notice.Count != nil {
		t.Errorf("notice = %+v", notice)
	}
	hold := app.UploadHoldState{UploadHold: domain.UploadHold{Item: "youtube-x"}, Segments: 3, Bytes: 9}
	notice = newNoticeView(app.Notice{Code: app.NoticeUploadsHeld, Uploads: hold})
	if notice.Params["name"] != "youtube-x" || notice.Params["files"] != 3 || notice.Params["waiting"] != int64(9) {
		t.Errorf("notice = %+v", notice)
	}
	if notice := newNoticeView(app.Notice{Code: app.NoticeHoldLow, Bytes: 5}); notice.Params["bytes"] != int64(5) {
		t.Errorf("notice = %+v", notice)
	}
	if notice := newNoticeView(app.Notice{Code: app.NoticeDisk, Bytes: 5}); notice.Params["bytes"] != int64(5) {
		t.Errorf("notice = %+v", notice)
	}
}
