package web

import (
	"errors"
	"net/http"
	"slices"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

func (s *Server) getSession(c *call) (answer, error) {
	actor, bounds := c.user.Actor, s.bounds()
	view := sessionView{
		User:      sessionUserView{ID: actor.UserID(), Local: actor.Local(), Role: "user"},
		CSRF:      csrfValue(c.token),
		Language:  optionalText(c.user.Language),
		Languages: s.deps.Languages,
		ExpiresAt: optionalTime(c.user.ExpiresAt),
		Sessions:  c.user.Sessions,
		Version:   s.deps.Version, Build: s.assets.build, TimeZone: s.deps.TimeZone,
		DefaultCollection: optionalText(s.deps.Previews.Intake.Defaults.Collection),
		DefaultExtras:     newDefaultExtras(s.deps.Previews.Intake.Defaults),
		RetentionDays:     positive(s.deps.Limits.RetentionDays),
		Limits: limitsView{
			Links: app.MaxLinks, ListBytes: listBytes, EntriesPerLink: bounds.EntriesPerLink,
			QueuedJobs: bounds.QueuedJobs, Previews: bounds.Previews,
			ChannelIntervalSeconds: int(app.MinUserChannelInterval.Seconds()),
		},
	}
	if actor.Admin() {
		view.User.Role = "admin"
		view.Limits.ChannelIntervalSeconds = 0
	}
	return ok(view), nil
}

type languageRequest struct {
	Language string `json:"language"`
}

func (s *Server) putLanguage(c *call) (answer, error) {
	var request languageRequest
	if err := c.read(&request); err != nil {
		return answer{}, err
	}
	if !slices.Contains(s.deps.Languages, request.Language) {
		return answer{}, badField("language")
	}
	if err := s.deps.Access.SetLanguage(c.r.Context(), c.user.Actor, request.Language); err != nil {
		return answer{}, err
	}
	return answer{status: http.StatusNoContent}, nil
}

func (s *Server) getOverview(c *call) (answer, error) {
	overview, err := s.deps.View.Overview(c.r.Context(), c.user.Actor)
	if err != nil {
		return answer{}, err
	}
	return ok(s.overviewView(c.user.Actor, overview)), nil
}

type resumeRequest struct {
	// Site is a host name, for example the one of a job.
	Site string `json:"site"`
}

type resumeView struct {
	// Jobs counts the jobs that go on now.
	Jobs int `json:"jobs"`
}

// resumeSite ends the pause of a site after a bot check.
func (s *Server) resumeSite(c *call) (answer, error) {
	var request resumeRequest
	if err := c.read(&request); err != nil {
		return answer{}, err
	}
	jobs, err := s.deps.Sites.Resume(c.r.Context(), c.user.Actor, request.Site)
	if errors.Is(err, app.ErrSite) {
		return answer{}, badField("site")
	}
	if err != nil {
		return answer{}, err
	}
	return ok(resumeView{Jobs: jobs}), nil
}

func (s *Server) getSetup(c *call) (answer, error) {
	report, err := s.deps.Setup.Report(c.r.Context(), c.user.Actor)
	if err != nil {
		return answer{}, err
	}
	return ok(newSetupView(report)), nil
}

func (s *Server) checkSetup(c *call) (answer, error) {
	report, err := s.deps.Setup.Check(c.r.Context(), c.user.Actor)
	if err != nil {
		return answer{}, err
	}
	return ok(newSetupView(report)), nil
}
