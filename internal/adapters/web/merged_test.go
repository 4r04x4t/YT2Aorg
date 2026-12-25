package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// shelf is an archive.org that holds the videos with these IDs.
type shelf struct {
	ports.Archive
	ids []string
	err error
}

func (s shelf) Find(_ context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	for _, id := range s.ids {
		if id == info.ID {
			name := info.Extractor + "-" + id
			return domain.ExistingItem{Identifier: name, URL: archiveHost + "details/" + name, HasMedia: true}, true, nil
		}
	}
	return domain.ExistingItem{}, false, s.err
}

type plainItems struct{}

func (plainItems) Identifier(info domain.Info) string { return info.Extractor + "-" + info.ID }
func (plainItems) Metadata(domain.Info, string, map[string][]string) domain.Metadata {
	return domain.Metadata{}
}
func (plainItems) Scrub(raw []byte) ([]byte, error) { return raw, nil }

const (
	stored = "aaaaaaaaaaa"
	open   = "bbbbbbbbbbb"
)

func withShelf(archive shelf) func(*fixture, *Deps) {
	return func(_ *fixture, deps *Deps) {
		deps.Previews.Intake.Archived = app.ArchivedVideos{Archive: archive, Items: plainItems{}}
	}
}

// What archive.org has already costs no request to the site and gets no job.
func TestPreviewLeavesArchivedVideosOut(t *testing.T) {
	t.Parallel()

	f := newFixture(t, withShelf(shelf{ids: []string{stored}}))
	f.resolver.info = func(url string) (domain.Info, error) {
		if strings.Contains(url, stored) {
			return domain.Info{}, errors.New("the site was asked about an archived video")
		}
		return domain.Info{ID: open, Extractor: "youtube", WebpageURL: url, Title: "New", Availability: "public"}, nil
	}
	b := f.login(userID)
	preview := b.preview(watch(stored) + "\n" + watch(open))
	path := "/api/v1/previews/" + preview.ID
	shows(t, "preview", b.get(path, nil), body{
		"state": "ready", "links_accepted": 2, "video_count": 2, "open_count": 1, "archived_count": 1, "archived_unsure": false,
		"videos.0.item_url": archiveHost + "details/youtube-" + stored, "videos.0.checked": false, "videos.1.item_url": nil,
	})
	var result archiveView
	shows(t, "result", b.call("POST", path+"/archive", body{"collection": "mine"}, http.StatusOK, &result), body{
		"archived": 1, "queued.0.title": "New",
	})
	wantEqual(t, "jobs", len(result.Queued), 1)

	// With nothing left there is nothing to confirm, and no open preview is used up.
	for range f.deps.Previews.Intake.Bounds().Previews + 1 {
		preview = b.preview(watch(stored))
	}
	shows(t, "all archived", b.get("/api/v1/previews/"+preview.ID, nil), body{
		"state": app.BoardArchived, "open_count": 0, "videos.0.item_url": archiveHost + "details/youtube-" + stored,
	})
	b.refused("POST", "/api/v1/previews/"+preview.ID+"/archive", body{"collection": nil}, http.StatusConflict, "preview_not_ready")
}

func TestPreviewSaysWhenArchiveOrgDidNotAnswer(t *testing.T) {
	t.Parallel()

	b := newFixture(t, withShelf(shelf{err: errors.New("archive.org is down")})).login(userID)
	shows(t, "preview", b.get("/api/v1/previews/"+b.preview(watch(open)).ID, nil), body{
		"state": "ready", "open_count": 1, "archived_unsure": true,
	})
}

// openBox stores logins as they are.
type openBox struct{}

func (openBox) Seal(plain []byte) (string, error)  { return string(plain), nil }
func (openBox) Open(sealed string) ([]byte, error) { return []byte(sealed), nil }

func withLogins(f *fixture, deps *Deps) {
	deps.Previews.Intake.Access = &access.Guard{Sessions: f.store, Rules: f.store}
}

// A video that needs a login is no error: its job waits for the login. The page tells
// the administrator the command, and a user of the bot sees only that it waits.
func TestVideoThatNeedsALogin(t *testing.T) {
	t.Parallel()

	f := newFixture(t, withLogins)
	f.resolver.info = func(string) (domain.Info, error) { return domain.Info{}, domain.ErrAgeRestricted }
	b := f.login(userID)
	preview := b.preview(watch(open))
	path := "/api/v1/previews/" + preview.ID
	shows(t, "preview", b.get(path, nil), body{
		"state": "ready", "open_count": 1, "videos.0.notes.0.code": "access_session_age", "videos.0.checked": true,
	})
	shows(t, "result", b.call("POST", path+"/archive", body{"collection": nil}, http.StatusOK, nil), body{"queued.0.state": "queued"})

	job := f.addJob(userID, watch("closed"), domain.JobNeedsSession)
	shows(t, "job", b.get("/api/v1/jobs/"+job.ID, nil), body{
		"state": "needs_session", "can_retry": true, "can_cancel": true, "problem.command": nil,
	})
	shows(t, "overview of the user", b.get("/api/v1/overview", nil), body{"notices.0.code": "needs_session", "notices.0.count": 1})
	shows(t, "overview", f.login(adminID).get("/api/v1/overview", nil), body{
		"counts.needs_session": 1, "counts.blocked": 0, "notices.0.code": "needs_session",
	})
}

// Whose login may be used is decided by who is logged in to the page: everybody has
// only the own ones, and the administrator of the server is a person, too.
func TestLookupsUseOnlyTheOwnLogin(t *testing.T) {
	t.Parallel()

	const cookies = "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t1893456000\tLOGIN_INFO\tsecret\n" +
		".youtube.com\tTRUE\t/\tTRUE\t1893456000\tSAPISID\tsecret\n"
	f := newFixture(t, withLogins)
	f.resolver.info = func(string) (domain.Info, error) { return domain.Info{}, domain.ErrLoginRequired }
	note := func(user int64) any {
		t.Helper()
		b := f.login(user)
		preview := b.preview(watch(open))
		if len(preview.Videos) != 1 || len(preview.Videos[0].Notes) != 1 {
			t.Fatalf("user %d: %+v", user, preview)
		}
		return preview.Videos[0].Notes[0].Code
	}
	for _, user := range []int64{0, userID} {
		wantEqual(t, "without a login", note(user), any("access_session_login"))
	}
	sessions := &access.Sessions{Store: f.store, Box: openBox{}, Waiters: f.store}
	if _, err := sessions.Add(t.Context(), domain.OwnerOf(0), access.NewSession{Site: "youtube.com", Cookies: []byte(cookies)}); err != nil {
		t.Fatal(err)
	}
	wantEqual(t, "of somebody else", note(userID), any("access_session_login"))
	if seen := f.resolver.sessions(); seen != 0 {
		t.Fatalf("%d lookups of a user had a login", seen)
	}
	f.login(0).preview(watch(open))
	if seen := f.resolver.sessions(); seen == 0 {
		t.Error("the login of the local administrator was not used")
	}
}

// A members-only video is left alone unless somebody chose otherwise, and nobody can
// choose to publish such videos without the recorded confirmation.
func TestClosedVideosAreNeverAnnouncedAsPublished(t *testing.T) {
	t.Parallel()

	f := newFixture(t, withLogins)
	f.resolver.info = func(url string) (domain.Info, error) {
		return domain.Info{
			ID: open, Extractor: "youtube", WebpageURL: url, Title: "Club", Availability: "subscriber_only", ChannelID: "UCaaaaaaaaaaaaaaaaaaaaaa",
		}, nil
	}
	b := f.login(adminID)
	for _, step := range []struct {
		mode domain.MembersMode
		want string
	}{
		{"", "access_skip"}, {domain.MembersKeepPrivate, "access_keep"},
	} {
		if step.mode != "" {
			rule := domain.MembersRule{Mode: step.mode}
			if err := f.store.SetMembersRule(t.Context(), rule, nil); err != nil {
				t.Fatal(err)
			}
		}
		preview := b.preview(watch(open))
		if len(preview.Videos) != 1 || len(preview.Videos[0].Notes) != 1 || preview.Videos[0].Notes[0].Code != step.want {
			t.Errorf("%q: %+v", step.mode, preview.Videos)
		}
		b.call("DELETE", "/api/v1/previews/"+preview.ID, nil, http.StatusNoContent, nil)
	}
	if f.store.SetMembersRule(t.Context(), domain.MembersRule{Mode: domain.MembersPublish}, nil) == nil {
		t.Error("the choice to publish was stored without a confirmation")
	}
}

// A channel that is too large for a preview comes with the ways that have no limit.
func TestTooManyVideosNameTheWayOut(t *testing.T) {
	t.Parallel()

	const list = "https://www.youtube.com/playlist?list=PLaaaaaaaaaaaaaaaa"
	f := newFixture(t, withShelf(shelf{ids: []string{stored}}), func(_ *fixture, deps *Deps) {
		deps.Previews.Intake.Limits.EntriesPerLink = 1
		deps.AddCommand = func(link string) string { return "yt2aorg jobs add " + link }
	})
	f.resolver.list = map[string][]ports.Entry{list: {
		{ID: stored, Extractor: "youtube", URL: watch(stored)}, {ID: open, Extractor: "youtube", URL: watch(open)},
		{ID: "ccccccccccc", Extractor: "youtube", URL: watch("ccccccccccc")},
	}}
	for user, command := range map[int64]any{adminID: "yt2aorg jobs add " + list, userID: nil} {
		b := f.login(user)
		shows(t, "refusal", b.get("/api/v1/previews/"+b.preview(list).ID, nil), body{
			"state": "empty", "refused.0.code": "entries_limit", "refused.0.command": command, "refused.0.params.total": 3,
			"refused.0.params.archived": 1, "refused.0.params.left": 2, "refused.0.params.videos": 1,
		})
	}
}

// Twitch deletes its broadcasts, so the page shows until when, and warns of a collection
// that keeps nothing either.
func TestPreviewOfPastBroadcasts(t *testing.T) {
	t.Parallel()

	const channel = "https://www.twitch.tv/examplestreamer/videos?filter=archives"
	f := newFixture(t)
	began := time.Now().Add(-3 * 24 * time.Hour).UTC().Truncate(time.Second)
	entry := func(id string, started time.Time) ports.Entry {
		return ports.Entry{ID: "v" + id, Extractor: "twitch:vod", URL: "https://www.twitch.tv/videos/" + id, Title: "Show " + id, StartedAt: started}
	}
	f.resolver.lists = func(string) []ports.Entry {
		running := entry("3", time.Now())
		running.Running = true
		return []ports.Entry{entry("2", began.Add(24*time.Hour)), entry("1", began), running}
	}
	f.resolver.info = func(url string) (domain.Info, error) {
		info := domain.Info{ID: "v1", Extractor: "twitch:vod", WebpageURL: url, Title: "Show", Availability: "public"}
		if strings.HasSuffix(url, "/3") {
			info.LiveStatus, info.KeptBySite = "is_live", true
		}
		return info, nil
	}
	b := f.login(adminID)
	preview := b.preview(channel)
	if preview.Deletion == nil || !preview.Deletion.StartedAt.Equal(began) || !preview.SiteDeletes || preview.VideoCount != 3 {
		t.Fatalf("preview = %+v", preview)
	}
	codes := []string{}
	for _, note := range preview.Videos[2].Notes {
		codes = append(codes, note.Code)
	}
	if strings.Join(codes, " ") != "kept_by_site" {
		t.Errorf("notes of the running stream = %q", codes)
	}
	var result archiveView
	b.call("POST", "/api/v1/previews/"+preview.ID+"/archive", body{"collection": "mine"}, http.StatusOK, &result)
	if result.Awaited != 1 || len(result.Queued) != 3 {
		t.Fatalf("result = %+v", result)
	}
	// The queue takes the oldest one first, which Twitch deletes first.
	next, _, err := f.store.Lease(t.Context(), "w", time.Hour)
	if err != nil || !strings.HasSuffix(next.URL, "/1") {
		t.Errorf("first job = %s, %v", next.URL, err)
	}
}
