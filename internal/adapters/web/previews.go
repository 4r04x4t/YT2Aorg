package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type previewRequest struct {
	Text string `json:"text"`
}

func (s *Server) postPreview(c *call) (answer, error) {
	user := c.user.Actor.UserID()
	if !s.lists.enter(user) {
		return answer{}, &app.TooOftenError{Wait: listWait}
	}
	defer s.lists.leave(user)
	var request previewRequest
	if err := c.read(&request); err != nil {
		return answer{}, err
	}
	if len(request.Text) > listBytes {
		return answer{}, errTooLarge
	}
	preview, err := s.deps.Previews.Start(c.user.Actor, request.Text)
	if err != nil {
		return answer{}, err
	}
	return answer{
		status: http.StatusAccepted, location: "/api/v1/previews/" + preview.ID, body: s.previewView(c.user.Actor, preview),
	}, nil
}

// previewID returns the ID in the address, or the error for an unknown one.
func previewID(c *call) (string, error) {
	id := c.r.PathValue("id")
	if !validID(id) {
		return "", app.ErrPreviewUnknown
	}
	return id, nil
}

func (s *Server) getPreview(c *call) (answer, error) {
	id, err := previewID(c)
	if err != nil {
		return answer{}, err
	}
	preview, err := s.deps.Previews.Get(c.user.Actor, id)
	if err != nil {
		return answer{}, err
	}
	return ok(s.previewView(c.user.Actor, preview)), nil
}

func (s *Server) deletePreview(c *call) (answer, error) {
	id, err := previewID(c)
	if err == nil {
		err = s.deps.Previews.Discard(c.user.Actor, id)
	}
	if err != nil && !errors.Is(err, app.ErrPreviewUnknown) {
		return answer{}, err
	}
	return answer{status: http.StatusNoContent}, nil
}

// archiveRequest is the choice for all videos. No collection means the
// public collection, not the default of the server.
type archiveRequest struct {
	Collection *string `json:"collection"`
	Streams    *string `json:"streams"`
	// Comments and Chat replace the settings of the server for these videos.
	Comments *string `json:"comments"`
	Chat     *string `json:"chat"`
}

func (s *Server) archivePreview(c *call) (answer, error) {
	id, err := previewID(c)
	if err != nil {
		return answer{}, err
	}
	var request archiveRequest
	if err := c.read(&request); err != nil {
		return answer{}, err
	}
	choice := app.ArchiveChoice{}
	if request.Collection != nil {
		choice.Collection = *request.Collection
	}
	if request.Streams != nil {
		choice.Streams = domain.StreamMode(*request.Streams)
		if choice.Streams != domain.StreamsMux && choice.Streams != domain.StreamsSeparate {
			return answer{}, badField("streams")
		}
	}
	if err := request.extras(&choice); err != nil {
		return answer{}, err
	}
	result, err := s.deps.Previews.Archive(c.r.Context(), c.user.Actor, id, choice)
	if err != nil {
		return answer{}, err
	}
	pauses, err := s.pausesFor(c.r.Context(), result.Queued)
	if err != nil {
		return answer{}, err
	}
	return ok(archiveView{
		Queued: s.jobViews(c.user.Actor, result.Queued), Existing: s.jobViews(c.user.Actor, result.Existing),
		ExistingOther: result.ExistingOther, NoRoom: result.NoRoom, NotRecorded: result.NotRecorded,
		Awaited: result.Awaited, Archived: result.Archived, Pauses: pauses,
	}), nil
}

// extras reads the choice for comments and chat.
func (r *archiveRequest) extras(choice *app.ArchiveChoice) error {
	if r.Comments != nil {
		choice.Comments = domain.CommentMode(*r.Comments)
		if (domain.CommentOptions{Mode: choice.Comments}).Validate() != nil {
			return badField("comments")
		}
	}
	if r.Chat != nil {
		choice.Chat = domain.ChatMode(*r.Chat)
		if choice.Chat.Validate() != nil {
			return badField("chat")
		}
	}
	return nil
}

// pausesFor names the sites that new jobs have to wait for.
func (s *Server) pausesFor(ctx context.Context, jobs []domain.Job) ([]pauseView, error) {
	if s.deps.Sites == nil {
		return pauseViews(nil), nil
	}
	links := make([]string, len(jobs))
	for at, job := range jobs {
		links[at] = job.URL
	}
	pauses, err := s.deps.Sites.PausedFor(ctx, links)
	return pauseViews(pauses), err
}

func pauseViews(pauses []domain.SitePause) []pauseView {
	views := make([]pauseView, len(pauses))
	for at, pause := range pauses {
		views[at] = pauseView{Site: clean(pause.Site), Until: optionalTime(pause.Until)}
	}
	return views
}
