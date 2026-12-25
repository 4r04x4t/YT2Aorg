package web

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

const (
	// reconnectMillis is how long a browser waits before it connects again.
	reconnectMillis = 3000
	// maxKnownJobs bounds the jobs whose visibility a stream remembers.
	maxKnownJobs = 5000
)

type helloEvent struct {
	Version string     `json:"version"`
	Build   string     `json:"build"`
	Time    *time.Time `json:"time"`
}

type progressEvent struct {
	JobID    string        `json:"job_id"`
	Progress *progressView `json:"progress"`
}

type goneEvent struct {
	JobID string `json:"job_id"`
}

type refreshEvent struct {
	Topics []string `json:"topics"`
}

type byeEvent struct {
	Reason string `json:"reason"`
}

// serveEvents keeps a connection open and tells the page what changed. There is
// no replay: after every connect the page loads its data again.
func (s *Server) serveEvents(c *call) {
	if !s.streams.enter(c.user.Session) {
		s.fail(c.w, c.r, &app.TooOftenError{Wait: time.Minute})
		return
	}
	defer s.streams.leave(c.user.Session)
	ended, stop := s.deps.Access.Watch(c.user.Session)
	defer stop()
	subscription := s.deps.Hub.Subscribe()
	defer subscription.Close()
	if collect := s.timing.collect; collect > 0 {
		subscription.Collect, subscription.ProgressEvery = collect, collect
	}

	header := c.w.Header()
	header.Set("Content-Type", "text/event-stream; charset=utf-8")
	header.Set("X-Accel-Buffering", "no")
	stream := &eventStream{
		server: s, actor: c.user.Actor, w: c.w, control: http.NewResponseController(c.w), visible: make(map[string]bool),
	}
	// Go ends the time limit for reading by itself once a request is complete, at
	// least in the version of today; the stream must not depend on that.
	_ = stream.control.SetReadDeadline(time.Time{})
	c.w.WriteHeader(http.StatusOK)
	stream.write(fmt.Sprintf("retry: %d\n\n", reconnectMillis))
	stream.event("hello", helloEvent{Version: s.deps.Version, Build: s.assets.build, Time: optionalTime(s.deps.Now())})

	ctx, cancel := context.WithCancel(c.r.Context())
	updates := make(chan app.HubUpdate)
	var reader sync.WaitGroup
	reader.Go(func() {
		for {
			update, err := subscription.Next(ctx)
			if err != nil {
				return
			}
			select {
			case updates <- update:
			case <-ctx.Done():
				return
			}
		}
	})
	defer reader.Wait()
	defer cancel()
	s.follow(ctx, stream, c.user.Session, ended, updates)
}

// follow sends events until the reader, the session or the server is gone.
func (s *Server) follow(
	ctx context.Context,
	stream *eventStream,
	session string,
	ended <-chan struct{},
	updates <-chan app.HubUpdate,
) {
	ticker := time.NewTicker(s.timing.keepAlive)
	defer ticker.Stop()
	for stream.err == nil {
		select {
		case <-ctx.Done():
			// Either the server stops, or nobody is there to read this.
			stream.event("bye", byeEvent{Reason: "stopping"})
			return
		case <-ended:
			stream.event("bye", byeEvent{Reason: "logged_out"})
			return
		case <-ticker.C:
			if !s.deps.Access.Alive(session) {
				stream.event("bye", byeEvent{Reason: "logged_out"})
				return
			}
			stream.write(": keep-alive\n\n")
		case update := <-updates:
			stream.send(ctx, update)
		}
	}
}

// eventStream writes to one reader. After the first error it writes nothing
// more.
type eventStream struct {
	server  *Server
	actor   app.Actor
	w       http.ResponseWriter
	control *http.ResponseController
	err     error
	// visible remembers which jobs the reader may see, for the frequent
	// progress events.
	visible map[string]bool
}

func (e *eventStream) write(text string) {
	if e.err != nil {
		return
	}
	_ = e.control.SetWriteDeadline(time.Now().Add(e.server.timing.event))
	if _, e.err = e.w.Write([]byte(text)); e.err == nil {
		e.err = e.control.Flush()
	}
}

func (e *eventStream) event(name string, data any) {
	encoded, err := json.Marshal(data)
	if err != nil {
		e.err = err
		return
	}
	e.write("event: " + name + "\ndata: " + string(encoded) + "\n\n")
}

// send asks the use cases about everything that changed, so that the rules about
// who may see what exist only once.
func (e *eventStream) send(ctx context.Context, update app.HubUpdate) {
	if len(e.visible) > maxKnownJobs {
		clear(e.visible)
	}
	for _, id := range slices.Sorted(maps.Keys(update.Jobs)) {
		e.job(ctx, id)
	}
	for _, id := range slices.Sorted(maps.Keys(update.Progress)) {
		e.progress(ctx, id, update.Progress[id])
	}
	for _, id := range slices.Sorted(maps.Keys(update.Previews)) {
		if preview, err := e.server.deps.Previews.Get(e.actor, id); err == nil {
			e.event("preview", e.server.previewView(e.actor, preview))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(update.ChannelRequests)) {
		if request, err := e.server.deps.ChannelRequests.Get(e.actor, id); err == nil {
			if view, err := e.server.channelRequestView(ctx, e.actor, request); err == nil {
				e.event("channel_request", view)
			}
		}
	}
	if update.Server {
		if state, err := e.server.deps.View.Server(ctx, e.actor); err == nil {
			e.event("server", newServerView(state))
		}
	}
	if len(update.Topics) > 0 {
		e.event("refresh", refreshEvent{Topics: slices.Sorted(maps.Keys(update.Topics))})
	}
}

// job sends a changed job, or that it is gone when the reader knew it.
func (e *eventStream) job(ctx context.Context, id string) {
	job, err := e.server.deps.Jobs.Get(ctx, e.actor, id)
	if err == nil {
		e.visible[id] = true
		e.event("job", e.server.jobView(e.actor, job))
		return
	}
	if e.visible[id] && ctx.Err() == nil {
		e.event("job_gone", goneEvent{JobID: id})
	}
	delete(e.visible, id)
}

func (e *eventStream) progress(ctx context.Context, id string, progress app.JobProgress) {
	visible, known := e.visible[id]
	if !known {
		_, err := e.server.deps.Jobs.Get(ctx, e.actor, id)
		visible = err == nil
		e.visible[id] = visible
	}
	if visible {
		e.event("progress", progressEvent{JobID: id, Progress: newProgressView(&progress)})
	}
}
