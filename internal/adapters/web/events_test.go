package web

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// serving runs the server on a real listener until stop is called.
func (f *fixture) serving() (address string, stop func()) {
	f.t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		f.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(f.t.Context())
	done := make(chan error, 1)
	go func() { done <- f.server.Run(ctx, listener) }()
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				f.t.Errorf("run: %v", err)
			}
		case <-time.After(30 * time.Second):
			f.t.Error("the server does not stop")
		}
	}
	f.t.Cleanup(stop)
	return listener.Addr().String(), stop
}

type event struct{ name, data string }

// follow opens an event stream and passes on its events.
func (b *browser) follow(address string) (events <-chan event, hangUp func()) {
	b.f.t.Helper()
	b.host = address
	ctx, cancel := context.WithCancel(b.f.t.Context())
	request, err := http.NewRequestWithContext(ctx, "GET", "http://"+address+"/api/v1/events", nil)
	if err != nil {
		b.f.t.Fatal(err)
	}
	request.AddCookie(b.cookie)
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	response, err := client.Do(request)
	if err != nil {
		b.f.t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") ||
		response.Header.Get("X-Accel-Buffering") != "no" || response.Header.Get("Cache-Control") != "no-store" {
		b.f.t.Fatalf("events = %d %v", response.StatusCode, response.Header)
	}
	stream := make(chan event, 100)
	go func() {
		defer close(stream)
		defer func() { _ = response.Body.Close() }()
		reader := bufio.NewScanner(response.Body)
		reader.Buffer(nil, 1<<20)
		var current event
		for reader.Scan() {
			line := reader.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				current.name = line[len("event: "):]
			case strings.HasPrefix(line, "data: "):
				current.data = line[len("data: "):]
			case line == "" && current.name != "":
				stream <- current
				current = event{}
			}
		}
	}()
	return stream, cancel
}

// next waits for an event of one kind and skips the others.
func next(t *testing.T, events <-chan event, name string, into any) event {
	t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		select {
		case got, open := <-events:
			if !open {
				t.Fatalf("the stream ended before %s", name)
			}
			if got.name != name {
				continue
			}
			if into != nil {
				if err := json.Unmarshal([]byte(got.data), into); err != nil {
					t.Fatal(err)
				}
			}
			return got
		case <-deadline:
			t.Fatalf("no event %s", name)
		}
	}
}

// none makes sure that a marker arrives without an event of one kind before it.
func none(t *testing.T, f *fixture, events <-chan event, forbidden ...string) {
	t.Helper()
	f.hub.Refresh("marker")
	for got := range events {
		if got.name == "refresh" && strings.Contains(got.data, "marker") {
			return
		}
		for _, name := range forbidden {
			if got.name == name {
				t.Errorf("a stream shows what it must not: %+v", got)
			}
		}
	}
	t.Error("the stream ended")
}

func TestEventsFollowTheOwnJobsOnly(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	own, foreign := f.addJob(userID, watch("own"), domain.JobDownloading), f.addJob(otherID, watch("foreign"), domain.JobBlocked)
	address, _ := f.serving()
	b := f.login(userID)
	events, hangUp := b.follow(address)
	defer hangUp()
	var hello helloEvent
	next(t, events, "hello", &hello)
	if hello.Version != "0.3.0" || hello.Build != f.server.assets.build {
		t.Errorf("hello = %+v", hello)
	}

	f.hub.Changed(foreign.ID)
	f.hub.Changed(own.ID)
	var job jobView
	if got := next(t, events, "job", &job); job.ID != own.ID || strings.Contains(got.data, foreign.ID) {
		t.Fatalf("job = %+v", job)
	}
	for _, target := range []domain.Job{foreign, own} {
		runner, err := f.hub.Runner(func(context.Context, domain.Job, func(app.Event)) (app.ArchiveJobRunner, error) {
			return runnerFunc(func(ctx context.Context) {
				ports.ReportProgress(ctx, ports.TransferProgress{Step: ports.StepDownload, Done: 7})
			}), nil
		})(t.Context(), target, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := runner.ArchiveMany(t.Context(), nil, app.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	var progress progressEvent
	if next(t, events, "progress", &progress); progress.JobID != own.ID || progress.Progress.DoneBytes != 7 {
		t.Errorf("progress = %+v", progress)
	}
	f.hub.Changed(foreign.ID)
	none(t, f, events, "job", "progress", "job_gone")

	// The job is given to somebody else, so for this reader it is gone.
	f.hub.ServerChanged()
	var server serverView
	if next(t, events, "server", &server); server.Queue != "running" || server.Workers.Video.Busy != 1 {
		t.Errorf("server = %+v", server)
	}
}

func TestEventsOfPreviewsAndChannels(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	address, _ := f.serving()
	b, stranger := f.login(userID), f.login(otherID)
	events, hangUp := b.follow(address)
	defer hangUp()
	foreign, hangUpToo := stranger.follow(address)
	defer hangUpToo()
	next(t, events, "hello", nil)
	next(t, foreign, "hello", nil)

	preview := b.preview(watch("one"))
	var shown previewView
	for shown.State != "ready" {
		next(t, events, "preview", &shown)
	}
	if shown.ID != preview.ID || len(shown.Videos) != 1 {
		t.Errorf("preview = %+v", shown)
	}
	added := b.addition(body{"url": "https://www.youtube.com/channel/" + exampleChannel, "collection": "mine"})
	var request channelRequestView
	if next(t, events, "channel_request", &request); request.ID != added.ID || request.State != "done" {
		t.Errorf("channel request = %+v", request)
	}
	var refresh refreshEvent
	b.host = "127.0.0.1"
	b.call("POST", "/api/v1/channels/"+exampleChannel+"/pause", nil, http.StatusOK, nil)
	if next(t, events, "refresh", &refresh); len(refresh.Topics) != 1 || refresh.Topics[0] != "channels" {
		t.Errorf("refresh = %+v", refresh)
	}
	none(t, f, foreign, "preview", "channel_request")
}

func TestEventsEnd(t *testing.T) {
	t.Parallel()

	reason := func(t *testing.T, events <-chan event) string {
		t.Helper()
		var bye byeEvent
		next(t, events, "bye", &bye)
		if _, open := <-events; open {
			t.Error("the stream goes on after bye")
		}
		return bye.Reason
	}
	t.Run("logout", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		// The end must not wait for the next look at the session.
		f.server.timing.keepAlive = time.Hour
		address, _ := f.serving()
		b := f.login(userID)
		events, hangUp := b.follow(address)
		defer hangUp()
		next(t, events, "hello", nil)
		b.host = "localhost"
		b.call("DELETE", "/api/v1/session", nil, http.StatusNoContent, nil)
		if got := reason(t, events); got != "logged_out" {
			t.Errorf("reason = %q", got)
		}
	})
	t.Run("expired session", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		address, _ := f.serving()
		events, hangUp := f.login(userID).follow(address)
		defer hangUp()
		next(t, events, "hello", nil)
		f.advance(8 * 24 * time.Hour)
		if got := reason(t, events); got != "logged_out" {
			t.Errorf("reason = %q", got)
		}
	})
	t.Run("server stops", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		address, stop := f.serving()
		events, hangUp := f.login(userID).follow(address)
		defer hangUp()
		next(t, events, "hello", nil)
		started := time.Now()
		stop()
		if took := time.Since(started); took > shutdownTimeout {
			t.Errorf("an open stream held up the shutdown for %s", took)
		}
		if got := reason(t, events); got != "stopping" {
			t.Errorf("reason = %q", got)
		}
	})
}

// Not parallel: it counts the goroutines of the process.
func TestEventStreamsLeaveNothingBehind(t *testing.T) {
	f := newFixture(t)
	address, stop := f.serving()
	b := f.login(userID)
	before := runtime.NumGoroutine()
	for range 10 {
		var streams []func()
		for range maxStreamsPerSession {
			events, hangUp := b.follow(address)
			next(t, events, "hello", nil)
			streams = append(streams, hangUp)
		}
		b.refused("GET", "/api/v1/events", nil, http.StatusTooManyRequests, "rate_limited")
		for _, hangUp := range streams {
			hangUp()
		}
		eventually(t, "all streams are closed", func() bool {
			f.server.streams.mu.Lock()
			defer f.server.streams.mu.Unlock()
			return f.server.streams.total == 0 && len(f.server.streams.sessions) == 0
		})
		f.advance(time.Minute) // for the rate limit
	}
	eventually(t, "no goroutine is left", func() bool { return runtime.NumGoroutine() <= before+2 })
	stop()
}

func TestReaderThatNeverReads(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	for range 200 {
		if _, err := f.store.Enqueue(t.Context(), domain.Job{
			URL: "https://a.example/" + strings.Repeat("x", 4000) + time.Now().String(), UserID: userID,
		}); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := f.store.List(t.Context(), domain.JobFilter{}, domain.JobPage{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	f.server.timing.event = 300 * time.Millisecond
	address, _ := f.serving()
	b := f.login(userID)
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, "GET /api/v1/events HTTP/1.1\r\nHost: "+address+"\r\nCookie: "+
		b.cookie.Name+"="+b.cookie.Value+"\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	// Whoever does not read holds up neither the hub nor other readers.
	events, hangUp := b.follow(address)
	defer hangUp()
	next(t, events, "hello", nil)
	streams := func() int {
		f.server.streams.mu.Lock()
		defer f.server.streams.mu.Unlock()
		return f.server.streams.total
	}
	wantEqual(t, "open streams", streams(), 2)
	// As soon as the buffers of the connection are full, the server gives up on the
	// reader, who still holds it.
	eventually(t, "the end of the stream that nobody reads", func() bool {
		for _, job := range jobs {
			f.hub.Changed(job.ID)
		}
		next(t, events, "job", nil)
		return streams() == 1
	})
	b.host = "127.0.0.1"
	b.get("/api/v1/jobs?view=queue", nil)
}
