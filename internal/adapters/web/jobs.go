package web

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	defaultPage  = 50
	maxPage      = 100
	maxOffset    = 1_000_000
	maxSearch    = 200
	viewQueue    = "queue"
	viewStopped  = "attention"
	viewFinished = "history"
)

type jobsView struct {
	Jobs    []jobView `json:"jobs"`
	HasMore bool      `json:"has_more"`
}

// viewStates are the states of one tab.
func viewStates(view string) []domain.JobState {
	switch view {
	case viewQueue:
		return append([]domain.JobState{domain.JobQueued}, app.ActiveStates()...)
	case viewStopped:
		return append(app.StoppedStates(), domain.JobNeedsSession)
	case viewFinished:
		return []domain.JobState{domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobCancelled}
	default:
		return nil
	}
}

func (s *Server) listJobs(c *call) (answer, error) {
	query := c.r.URL.Query()
	states := viewStates(query.Get("view"))
	if states == nil {
		return answer{}, badField("view")
	}
	if state := domain.JobState(query.Get("state")); state != "" {
		if !slices.Contains(states, state) {
			return answer{}, badField("state")
		}
		states = []domain.JobState{state}
	}
	text := strings.TrimSpace(query.Get("q"))
	if utf8.RuneCountInString(text) > maxSearch || !utf8.ValidString(text) {
		return answer{}, badField("q")
	}
	limit, offset, err := page(query)
	if err != nil {
		return answer{}, err
	}
	jobs, more, err := s.deps.Jobs.List(c.r.Context(), c.user.Actor, app.JobQuery{
		States: states, Text: text, LastEnded: query.Get("view") == viewFinished,
		NextFirst: query.Get("view") == viewQueue, Limit: limit, Offset: offset,
	})
	if err != nil {
		return answer{}, err
	}
	return ok(jobsView{Jobs: s.jobViews(c.user.Actor, jobs), HasMore: more}), nil
}

// page reads limit and offset.
func page(query url.Values) (limit, offset int, err error) {
	limit = defaultPage
	if raw := query.Get("limit"); raw != "" {
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 || limit > maxPage {
			return 0, 0, badField("limit")
		}
	}
	if raw := query.Get("offset"); raw != "" {
		if offset, err = strconv.Atoi(raw); err != nil || offset < 0 || offset > maxOffset {
			return 0, 0, badField("offset")
		}
	}
	return limit, offset, nil
}

func jobID(c *call) (string, error) {
	id := c.r.PathValue("id")
	if !validID(id) {
		return "", domain.ErrJobNotFound
	}
	return id, nil
}

func (s *Server) getJob(c *call) (answer, error) { return s.oneJob(c, s.deps.Jobs.Get) }

func (s *Server) retryJob(c *call) (answer, error) { return s.oneJob(c, s.deps.Jobs.Retry) }

func (s *Server) cancelJob(c *call) (answer, error) { return s.oneJob(c, s.deps.Jobs.Cancel) }

func (s *Server) oneJob(c *call, action func(context.Context, app.Actor, string) (domain.Job, error)) (answer, error) {
	id, err := jobID(c)
	if err != nil {
		return answer{}, err
	}
	job, err := action(c.r.Context(), c.user.Actor, id)
	if err != nil {
		return answer{}, err
	}
	live, err := s.liveView(c.r.Context(), job)
	if err != nil {
		return answer{}, err
	}
	return ok(jobDetailView{jobView: s.jobView(c.user.Actor, job), Live: live, Extras: newJobExtrasView(job)}), nil
}

// liveView counts the uploaded parts of a recording. It is nil for a video.
func (s *Server) liveView(ctx context.Context, job domain.Job) (*liveView, error) {
	if job.Kind != domain.JobLive {
		return nil, nil
	}
	view := &liveView{FromStart: job.LiveFromStart, FirstCapturedAt: optionalTime(job.FirstCapturedAt)}
	if s.deps.LiveSegments == nil {
		return view, nil
	}
	segments, err := s.deps.LiveSegments(ctx, job.ID)
	if err != nil {
		return nil, err
	}
	var first time.Time
	for _, segment := range segments {
		if !segment.UploadedAt.IsZero() {
			view.PartsUploaded++
		}
		if first.IsZero() || segment.StartedAt.Before(first) {
			first = segment.StartedAt
		}
	}
	if view.FirstCapturedAt == nil {
		view.FirstCapturedAt = optionalTime(first)
	}
	return view, nil
}
