package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// oneVideoSource is a list on another site with one video.
type oneVideoSource struct {
	id, extractor, page string
	probes              int
}

func (s *oneVideoSource) Entries(context.Context, string, domain.FetchOptions) ([]ports.Entry, error) {
	return []ports.Entry{{ID: "url-1", Extractor: s.extractor, URL: s.page, Title: "Film"}}, nil
}

func (s *oneVideoSource) Probe(context.Context, string, domain.FetchOptions) (domain.Info, error) {
	s.probes++
	raw, err := json.Marshal(map[string]any{"id": s.id, "extractor": s.extractor, "extractor_key": s.extractor,
		"webpage_url": s.page, "title": "Film", "filesize": 10})
	if err != nil {
		return domain.Info{}, err
	}
	return domain.ParseInfo(raw)
}

// watchSource lets the observer check a source of another site for some hours, and
// returns the jobs and what archive.org was asked. item answers for its metadata.
func watchSource(t *testing.T, source *oneVideoSource, item string, hours int) (jobs []domain.Job, asked []string) {
	t.Helper()
	var mu sync.Mutex
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, r.URL.String()+" "+r.URL.Query().Get("q"))
		if r.URL.Path == "/advancedsearch.php" {
			item := `{"response":{"numFound":0,"start":0,"docs":[]}}`
			_, _ = io.WriteString(w, item)
			return
		}
		_, _ = io.WriteString(w, item)
	}))
	t.Cleanup(server.Close)
	client, err := iarchive.New(iarchive.Credentials{}, iarchive.WithArchiveURL(server.URL), iarchive.WithS3URL(server.URL),
		iarchive.WithHTTPClient(server.Client()), iarchive.WithIdentifier(items{}.Identifier))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	clock := func() time.Time { return now }
	store, err := sqlstore.Open(t.Context(), filepath.Join(t.TempDir(), "jobs.sqlite"), sqlstore.WithNow(clock))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.CreateChannel(t.Context(), domain.Channel{ID: "generic:list", URL: "https://videos.example/list/9",
		Collection: "c", Auto: true, NextCheck: now.Add(-time.Hour), Options: domain.ChannelOptions{Interval: time.Hour, Backfill: true}}); err != nil {
		t.Fatal(err)
	}
	observer := &app.Observer{Channels: store, Jobs: store, Resolver: source, Archive: client,
		Archived: app.ArchivedVideos{Archive: client, Items: items{now: clock}}, Now: clock}
	for range hours {
		if _, err := observer.Scan(t.Context()); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Hour)
	}
	if jobs, err = store.List(t.Context(), domain.JobFilter{}, domain.JobPage{}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	return jobs, asked
}

const marker = "MARKER1234567890abcdef"

// Only the public form of an address leaves the computer.
func TestObserverAsksTheArchiveForThePublicAddress(t *testing.T) {
	source := &oneVideoSource{id: "film-77", extractor: "examplesite", page: "https://videos.example/watch/film-77?access_token=" + marker}
	jobs, asked := watchSource(t, source, `{}`, 1)
	if len(jobs) != 1 || len(asked) == 0 {
		t.Fatalf("%d jobs, asked %q", len(jobs), asked)
	}
	if text := strings.Join(asked, "\n"); strings.Contains(text, marker) || !strings.Contains(text, "videos.example/watch/film-77") {
		t.Errorf("archive.org was asked:\n%s", text)
	}
}

// A video whose item name is taken needs a job like any other one: it stops with an
// explanation. Before, the source was asked about it for ever.
func TestObserverQueuesAVideoWhoseItemNameIsTaken(t *testing.T) {
	source := &oneVideoSource{id: "video", extractor: "generic", page: "https://videos.example/b/video.mp4"}
	jobs, _ := watchSource(t, source, `{"metadata":{"identifier":"generic-video","originalurl":"https://videos.example/a/video.mp4"},
		"files":[{"name":"video.mp4","format":"MPEG4","size":"9","source":"original"}]}`, 3)
	if len(jobs) != 1 || source.probes != 1 {
		t.Errorf("%d jobs after %d looks", len(jobs), source.probes)
	}
}

func TestObserverErrorsAreLoggedWithoutAddresses(t *testing.T) {
	var out bytes.Buffer
	logger, err := (&wiring{sys: System{LogOutput: &out}}).serverLogger(config.Default())
	if err != nil {
		t.Fatal(err)
	}
	logObserverError(logger)(fmt.Errorf("channel generic:list: %w",
		errors.New("yt-dlp: Unsupported URL: https://videos.example/list/9?access_token="+marker)))
	if text := out.String(); strings.Contains(text, marker) || !strings.Contains(text, "https://videos.example/…") {
		t.Errorf("log = %s", text)
	}
}
