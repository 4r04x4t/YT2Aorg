package web

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// withExtras is a server that archives comments and chat next to every video.
func withExtras(_ *fixture, deps *Deps) {
	deps.Previews.Intake.Defaults.Comments = domain.CommentOptions{Mode: domain.CommentsTop, Limit: 70}
	deps.Previews.Intake.Defaults.Chat = domain.ChatMessages
}

// The page shows what the settings of the server archive next to a video, and the
// choice on it counts for these videos only.
func TestExtrasOfAPreview(t *testing.T) {
	t.Parallel()

	f := newFixture(t, withExtras)
	b := f.login(userID)
	shows(t, "session", b.get("/api/v1/session", nil), body{
		"default_extras.comments": "top", "default_extras.comment_limits.top": 70, "default_extras.chat": "messages",
	})
	preview := b.preview(watch(open))
	path := "/api/v1/previews/" + preview.ID
	shows(t, "preview", b.get(path, nil), body{
		"extras.comments": "top", "extras.comment_limits.all": 70, "extras.no_comments": nil,
		"extras.chat": "off", "extras.no_chat": "video",
	})
	b.refused("POST", path+"/archive", body{"comments": "some"}, http.StatusBadRequest, "bad_request")
	b.refused("POST", path+"/archive", body{"chat": "loud"}, http.StatusBadRequest, "bad_request")
	var result archiveView
	b.call("POST", path+"/archive", body{"collection": nil, "comments": "all", "chat": "off"}, http.StatusOK, &result)
	job, err := f.store.Get(t.Context(), result.Queued[0].ID)
	if err != nil || job.Options.Comments.Mode != domain.CommentsAll || job.Options.Comments.Limit != 70 || job.Options.Chat != domain.ChatOff {
		t.Errorf("options = %+v, %v", job.Options, err)
	}
	shows(t, "several videos", b.get("/api/v1/previews/"+b.preview(watch("one")+"\n"+watch("two")).ID, nil), body{
		"extras.comments": "top", "extras.comment_limits.top": 70, "extras.chat": "messages", "extras.no_chat": nil,
	})
}

// Of an only video the page says what there is to archive next to it, and it does not
// claim to know what nobody has seen yet.
func TestExtrasOfOneVideo(t *testing.T) {
	t.Parallel()

	info := func(status, raw string) domain.Info {
		return domain.Info{ID: open, Extractor: "youtube", Title: "One", Availability: "public", LiveStatus: status, Raw: json.RawMessage(raw)}
	}
	for name, test := range map[string]struct {
		info domain.Info
		err  error
		want body
	}{
		"without comments": {info("", `{"comment_count":0,"subtitles":{"live_chat":[{}]}}`), nil,
			body{"extras.comments": "off", "extras.no_comments": "video", "extras.chat": "messages", "extras.no_chat": nil}},
		"with comments": {info("", `{"comment_count":9}`), nil,
			body{"extras.comments": "top", "extras.comment_count": 9, "extras.no_comments": nil, "extras.no_chat": "video"}},
		"a stream that has just ended": {info("post_live", `{}`), nil,
			body{"extras.comments": "top", "extras.chat": "messages", "extras.no_chat": nil}},
		"a stream without a chat": {info("is_live", `{}`), nil,
			body{"extras.recording": true, "extras.no_comments": nil, "extras.chat": "off", "extras.no_chat": "video"}},
		"only after a login": {domain.Info{}, domain.ErrAgeRestricted,
			body{"extras.comments": "top", "extras.chat": "messages", "extras.no_chat": nil}},
		"a planned stream": {domain.Info{}, &domain.StreamNotStartedError{StartsAt: time.Now().Add(time.Hour)},
			body{"extras.recording": true, "extras.chat": "messages", "extras.no_chat": nil}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFixture(t, withLogins, withExtras)
			f.resolver.info = func(url string) (domain.Info, error) {
				test.info.WebpageURL = url
				return test.info, test.err
			}
			b := f.login(userID)
			shows(t, name, b.get("/api/v1/previews/"+b.preview(watch(open)).ID, nil), test.want)
		})
	}
}

// A finished job says what its item holds and lacks. Everybody sees it, and only an
// administrator the technical words behind it.
func TestExtrasOfAFinishedJob(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	finish := func(url string, change func(*domain.Job)) string {
		t.Helper()
		_, err := f.store.Enqueue(t.Context(), domain.Job{URL: url, UserID: userID, Options: domain.JobOptions{
			Comments: domain.CommentOptions{Mode: domain.CommentsTop}, Chat: domain.ChatMessagesAndAvatars,
		}})
		if err != nil {
			t.Fatal(err)
		}
		job, _, err := f.store.Lease(t.Context(), "w", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		job.State = domain.JobDone
		change(&job)
		if err := f.store.Complete(t.Context(), job); err != nil {
			t.Fatal(err)
		}
		return "/api/v1/jobs/" + job.ID
	}
	b := f.login(userID)
	shows(t, "complete", b.get(finish(watch("complete"), func(job *domain.Job) {
		job.ExtrasNoted, job.Extras = true, domain.ExtrasReport{
			Comments: &domain.CommentsReport{Count: 500, Total: 1200, Cut: domain.CutLimit},
			Chat:     &domain.ChatReport{Lines: 40, Last: time.Minute, Length: time.Hour, Avatars: true, MissingPictures: 2},
		}
	}), nil), body{
		"problem": nil, "extras.plan.comments": "top", "extras.plan.comment_limits.top": domain.DefaultTopComments,
		"extras.held.comments.count": 500, "extras.held.comments.total": 1200, "extras.held.comments.cut": "limit",
		"extras.held.chat.events": 40, "extras.held.chat.last_seconds": 60, "extras.held.chat.length_seconds": 3600,
		"extras.held.chat.avatars": true, "extras.held.chat.missing_pictures": 2,
	})
	gap := finish(watch("gap"), func(job *domain.Job) {
		job.ExtrasNoted, job.ErrorKind = true, app.ExtrasIncompleteKind
		job.ErrorMessage = (&app.ExtraWarning{Extra: app.ExtraComments, Gap: app.GapAll, Err: domain.ErrBotCheck}).Error()
	})
	want := body{
		"problem.key": "extras_incomplete", "problem.detail": nil, "extras.held.comments": nil, "extras.gaps.0.extra": "comments",
		"extras.gaps.0.gap": "missing", "extras.gaps.0.reason": "bot_check", "extras.gaps.0.pictures": nil,
	}
	shows(t, "gap", b.get(gap, nil), want)
	want["problem.detail"] = "comments not archived: " + domain.ErrBotCheck.Error()
	shows(t, "gap for the administrator", f.login(adminID).get(gap, nil), want)
	shows(t, "older version", b.get(finish(watch("old"), func(*domain.Job) {}), nil), body{"extras.held": nil, "extras.plan.chat": "messages+avatars"})
	twitch := f.addJob(userID, "https://www.twitch.tv/videos/1", domain.JobQueued)
	shows(t, "waiting job", b.get("/api/v1/jobs/"+twitch.ID, nil), body{"extras.held": nil, "extras.plan.emotes": true})
}
