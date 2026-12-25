package web

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type body = map[string]any

// preview starts a preview and waits until it is no longer being checked.
func (b *browser) preview(text string) previewView {
	b.f.t.Helper()
	response := b.do("POST", "/api/v1/previews", body{"text": text})
	location := response.Header.Get("Location")
	if response.StatusCode != http.StatusAccepted || !strings.HasPrefix(location, "/api/v1/previews/") {
		b.f.t.Fatalf("preview = %d, Location %q", response.StatusCode, location)
	}
	var preview previewView
	eventually(b.f.t, "the preview is ready", func() bool {
		preview, _ = b.board(location)
		return preview.State != app.BoardChecking
	})
	return preview
}

// board reads a preview past the rate limit of the API.
func (b *browser) board(location string) (previewView, error) {
	actor := b.f.actor(b.owner())
	board, err := b.f.deps.Previews.Get(actor, strings.TrimPrefix(location, "/api/v1/previews/"))
	return b.f.server.previewView(actor, board), err
}

func (b *browser) owner() int64 {
	b.f.t.Helper()
	user, err := b.f.deps.Access.Authenticate(b.f.t.Context(), app.SessionToken(b.cookie.Value))
	if err != nil {
		b.f.t.Fatal(err)
	}
	return user.Actor.UserID()
}

// mixedPreview is a preview of links of every kind, of which one already has a
// job of the same user and one a job of somebody else.
func mixedPreview(t *testing.T) (f *fixture, b *browser, preview previewView, existing domain.Job) {
	t.Helper()
	f = newFixture(t)
	f.resolver.info = func(url string) (domain.Info, error) {
		switch url {
		case watch("gone"):
			return domain.Info{}, domain.ErrUnavailable
		case watch("soon"):
			return domain.Info{}, &domain.StreamNotStartedError{StartsAt: time.Now().Add(time.Hour)}
		}
		return domain.Info{
			ID: "x", Extractor: "youtube", WebpageURL: url, Title: "Walk", Availability: "public", Duration: 754, Filesize: 188743680,
		}, nil
	}
	existing = f.addJob(userID, watch("one"), domain.JobBlocked)
	f.addJob(otherID, watch("two"), domain.JobQueued)
	b = f.login(userID)
	return f, b, b.preview(strings.Join([]string{
		watch("one"), watch("two"), watch("soon"), watch("gone"), watch("new"), "no link",
	}, "\n")), existing
}

func TestPreview(t *testing.T) {
	t.Parallel()

	f, b, preview, _ := mixedPreview(t)
	path := "/api/v1/previews/" + preview.ID
	shows(t, "preview", b.get(path, nil), body{
		"state": "ready", "links_total": 6, "links_accepted": 4, "video_count": 4, "size_bytes": nil, "collection_required": true,
		"refused.0.code": "unreadable", "refused.1.code": "unavailable", "videos.0.notes": []any{}, "videos.0.title": "Walk",
		"videos.0.size_bytes": 188743680, "videos.0.duration_seconds": 754, "videos.2.notes.0.code": "upcoming", "videos.2.kind": "live",
	})
	f.login(adminID).refused("GET", path, nil, http.StatusNotFound, "not_found")
	path += "/archive"
	b.refused("POST", path, body{"collection": nil, "streams": "mux"}, http.StatusUnprocessableEntity, "collection_required")
	b.refused("POST", path, body{"collection": "no blanks", "streams": "mux"}, http.StatusUnprocessableEntity, "collection_invalid")
	b.refused("POST", path, body{"collection": "mine", "streams": "small"}, http.StatusBadRequest, "bad_request")
	f.login(otherID).refused("POST", path, body{"collection": "mine"}, http.StatusNotFound, "not_found")
	f.advance(16 * time.Minute)
	b.refused("POST", path, body{"collection": "mine"}, http.StatusGone, "preview_expired")
	b.refused("GET", strings.TrimSuffix(path, "/archive"), nil, http.StatusNotFound, "not_found")
}

func TestArchive(t *testing.T) {
	t.Parallel()

	_, b, preview, existing := mixedPreview(t)
	archive := func() string {
		t.Helper()
		choice := body{"collection": "mine", "streams": "separate"}
		return b.call("POST", "/api/v1/previews/"+preview.ID+"/archive", choice, http.StatusOK, nil)
	}
	first := archive()
	shows(t, "result", first, body{
		"existing.0.id": existing.ID, "existing_other": 1, "no_room": 0, "queued.0.kind": "live", "queued.1.title": "Walk",
		"queued.1.collection": "mine", "queued.1.streams": "separate", "queued.1.owner.id": userID,
	})
	// A double click, or a lost answer, gets the same answer again.
	wantEqual(t, "second answer", archive(), first)
}

func TestSimultaneousArchiveQueuesOnce(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	b := f.login(0)
	preview := b.preview(watch("one"))
	var group sync.WaitGroup
	ids := make([]string, 5)
	for at := range ids {
		group.Go(func() {
			var result archiveView
			b.call("POST", "/api/v1/previews/"+preview.ID+"/archive", body{"collection": nil}, http.StatusOK, &result)
			if len(result.Queued) == 1 {
				ids[at] = result.Queued[0].ID
			}
		})
	}
	group.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("answers differ: %v", ids)
		}
	}
	jobs, err := f.store.List(t.Context(), domain.JobFilter{}, domain.JobPage{})
	if err != nil || len(jobs) != 1 || jobs[0].ChatID != 0 {
		t.Fatalf("jobs = %+v, %v", jobs, err)
	}
}

func TestPreviewLimitsAndErrors(t *testing.T) {
	t.Parallel()

	f := newFixture(t, func(_ *fixture, deps *Deps) {
		deps.Previews.Intake.Limits = app.IntakeLimits{Previews: 2, QueuedJobs: 1, EntriesPerLink: 1}
	})
	f.resolver.list = map[string][]ports.Entry{
		"https://www.youtube.com/playlist?list=PLaaaaaaaaaaaaaaaa": {{URL: watch("a")}, {URL: watch("b")}},
	}
	b := f.login(userID)
	for _, text := range []string{"", "  \n", "# only a comment\n", "\ufeff\r\n"} {
		b.refused("POST", "/api/v1/previews", body{"text": text}, http.StatusUnprocessableEntity, "links_empty")
	}
	b.refused("POST", "/api/v1/previews", body{"text": strings.Repeat("x", listBytes+1)}, http.StatusRequestEntityTooLarge, "too_large")

	empty := b.preview("no link at all\n" + strings.Repeat("y", 100_000))
	if empty.State != "empty" || len(empty.Refused) != 2 || len(empty.Refused[1].Link) != 300 || empty.VideoCount != 0 {
		t.Errorf("empty preview = %+v", empty.Refused)
	}
	large := b.preview("https://www.youtube.com/playlist?list=PLaaaaaaaaaaaaaaaa")
	if large.State != "empty" || large.Refused[0].Code != "entries_limit" || large.Refused[0].Params["videos"] != 1 {
		t.Errorf("playlist = %+v", large)
	}
	many := b.preview(watch("v"))
	b.call("DELETE", "/api/v1/previews/"+many.ID, nil, http.StatusNoContent, nil)
	b.refused("GET", "/api/v1/previews/"+many.ID, nil, http.StatusNotFound, "not_found")

	first, second := b.preview(watch("one")), b.preview(watch("two"))
	next := b.preview(watch("three"))
	b.refused("GET", "/api/v1/previews/"+first.ID, nil, http.StatusNotFound, "not_found")
	b.call("POST", "/api/v1/previews/"+second.ID+"/archive", body{"collection": nil}, http.StatusOK, nil)
	failure := b.refused("POST", "/api/v1/previews/"+next.ID+"/archive", body{"collection": nil}, http.StatusConflict, "queue_limit")
	if failure.Params["limit"] != 1.0 {
		t.Errorf("params = %v", failure.Params)
	}
	b.call("DELETE", "/api/v1/previews/"+next.ID, nil, http.StatusNoContent, nil)
	for range 2 { // previews in Telegram, which this page cannot discard
		if err := f.deps.Previews.Intake.Reserve(f.actor(userID)); err != nil {
			t.Fatal(err)
		}
	}
	failure = b.refused("POST", "/api/v1/previews", body{"text": watch("four")}, http.StatusConflict, "preview_limit")
	if failure.Params["minutes"] != 15.0 {
		t.Errorf("params = %v", failure.Params)
	}

	f.mu.Lock()
	f.missing[app.PartYtDlp] = true
	f.mu.Unlock()
	if _, err := f.gate.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.login(otherID).refused("POST", "/api/v1/previews", body{"text": watch("x")}, http.StatusServiceUnavailable, "not_ready")
}

func TestDiscardStopsALookup(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.resolver.wait = make(chan struct{})
	b := f.login(userID)
	var preview previewView
	b.call("POST", "/api/v1/previews", body{"text": watch("one") + "\n" + watch("two")}, http.StatusAccepted, &preview)
	if preview.State != "checking" || preview.LinksTotal != 2 || preview.ExpiresAt != nil {
		t.Fatalf("preview = %+v", preview)
	}
	b.refused("POST", "/api/v1/previews/"+preview.ID+"/archive", body{"collection": nil}, http.StatusConflict, "preview_not_ready")
	b.call("DELETE", "/api/v1/previews/"+preview.ID, nil, http.StatusNoContent, nil)
	intake, actor := f.deps.Previews.Intake, f.actor(userID)
	eventually(t, "the reservation is free again", func() bool {
		free := 0
		for intake.Reserve(actor) == nil {
			free++
		}
		for range free {
			intake.Release(actor)
		}
		return free == intake.Bounds().Previews
	})
}

func TestGenericSitesNeedAnAdministrator(t *testing.T) {
	t.Parallel()

	f := newFixture(t, func(_ *fixture, deps *Deps) { deps.Previews.Intake.Policy = adminOnlyPolicy{} })
	if preview := f.login(userID).preview("https://videos.example/a"); preview.State != "empty" || preview.Refused[0].Code != "not_allowed" {
		t.Errorf("user = %+v", preview)
	}
	if preview := f.login(adminID).preview("https://videos.example/a"); preview.State != "ready" {
		t.Errorf("administrator = %+v", preview)
	}
}

type adminOnlyPolicy struct{}

func (adminOnlyPolicy) Validate(_ context.Context, url string, admin bool) error {
	if strings.Contains(url, "10.0.0.") {
		return domain.ErrUnsafeLink
	}
	if !admin {
		return domain.ErrLinkNotAllowed
	}
	return nil
}
