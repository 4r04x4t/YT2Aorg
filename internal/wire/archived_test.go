package wire

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const heldLink = "https://www.youtube.com/watch?v=aaaaaaaaaaa"

// holdingArchive has the item of heldLink.
func holdingArchive(t *testing.T) []iarchive.Option {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := `{}`
		switch r.URL.Path {
		case "/metadata/youtube-aaaaaaaaaaa":
			answer = `{"metadata":{"originalurl":"` + heldLink + `"},"files":[{"name":"aaaaaaaaaaa.webm","format":"WebM"}]}`
		case "/advancedsearch.php":
			answer = `{"response":{"numFound":1,"start":0,"docs":[{"identifier":"youtube-aaaaaaaaaaa","format":["WebM"]}]}}`
		}
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(server.Close)
	return []iarchive.Option{iarchive.WithArchiveURL(server.URL), iarchive.WithHTTPClient(server.Client())}
}

// silentYtDlp is a yt-dlp that answers --version and counts every other call.
func silentYtDlp(t *testing.T, w *wiring, paths config.Paths) (calls func() int) {
	t.Helper()
	warningYtDlp(t, w, paths) // skips Windows
	note := filepath.Join(t.TempDir(), "called")
	script := "#!/bin/sh\n[ \"$1\" = --version ] && echo 2026.12.12 && exit\necho x >> '" + note + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(w.tools(paths).BinDir(), "yt-dlp"), []byte(script), 0o700); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	return func() int {
		data, _ := os.ReadFile(note) //nolint:gosec // G304: a file of this test
		return strings.Count(string(data), "\n")
	}
}

// jobs add and the workers of the server find an archived video without yt-dlp.
func TestArchivedVideoNeedsNoYtDlp(t *testing.T) {
	sys, _ := testSystem(t)
	sys.ArchiveOptions, sys.Now = holdingArchive(t), time.Now
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	calls := silentYtDlp(t, w, paths)
	service, err := w.newJobService(t.Context(), config.Default(), paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = service.Close() }()
	jobs, err := service.Add(t.Context(), []string{heldLink}, app.Options{})
	if err != nil || len(jobs) != 1 || jobs[0].State != domain.JobSkipped || !strings.HasSuffix(jobs[0].ItemURL, "/details/youtube-aaaaaaaaaaa") {
		t.Fatalf("jobs = %+v, %v", jobs, err)
	}

	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	components, closer, err := w.buildDefaultServer(t.Context(), config.Default(), paths, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closer.Close() }()
	store, ok := closer.(*sqlstore.Store)
	if !ok {
		t.Fatalf("closer = %T", closer)
	}
	job, err := store.Enqueue(t.Context(), domain.Job{URL: heldLink})
	if err != nil {
		t.Fatal(err)
	}
	runUntil(t, components[0], func() bool {
		if job, err = store.Get(t.Context(), job.ID); err != nil {
			t.Fatal(err)
		}
		return job.State == domain.JobSkipped
	})()
	if calls() > 0 {
		t.Error("yt-dlp was started for an archived video")
	}
}

// watchingServer returns the observer of a server that watches a channel with
// waiting videos.
func watchingServer(t *testing.T, cfg config.Config, ids ...string) (
	observe ServerComponent, state func(id string) string, calls func() int,
) {
	t.Helper()
	sys, _ := testSystem(t)
	sys.ArchiveOptions, sys.Now = holdingArchive(t), time.Now
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	calls = silentYtDlp(t, w, paths)
	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	cfg.Proxy, _ = fakeProxy(t) // the feed must not be fetched from the real site
	components, closer, err := w.buildDefaultServer(t.Context(), cfg, paths, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closer.Close() })
	store, ok := closer.(*sqlstore.Store)
	if !ok {
		t.Fatalf("closer = %T", closer)
	}
	id := "UC1234567890123456789012"
	if err := store.UpsertChannel(t.Context(), domain.Channel{ID: id, URL: "https://www.youtube.com/channel/" + id, Collection: "c", Auto: true}); err != nil {
		t.Fatal(err)
	}
	channel, err := store.GetChannel(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	var items []ports.ChannelFeedItem
	for _, video := range ids {
		items = append(items, ports.ChannelFeedItem{ID: video, URL: "https://www.youtube.com/watch?v=" + video})
	}
	if _, err := store.AddPendingChannelItems(t.Context(), channel, items); err != nil {
		t.Fatal(err)
	}
	return components[len(components)-1], func(video string) string {
		t.Helper()
		found, err := store.GetObservation(t.Context(), id, video)
		if err != nil {
			t.Fatal(err)
		}
		return found.Availability
	}, calls
}

// runUntil runs a part of the server until done, and returns a function that ends it.
func runUntil(t *testing.T, component ServerComponent, done func() bool) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); _ = component(ctx) }()
	stop = func() { cancel(); <-ended }
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			stop()
			t.Fatal("nothing happened")
		}
	}
	return stop
}

// The check of a watched channel asks archive.org about its waiting videos, too.
func TestObserverAsksTheArchiveFirst(t *testing.T) {
	observe, state, calls := watchingServer(t, config.Default(), "aaaaaaaaaaa")
	runUntil(t, observe, func() bool { return state("aaaaaaaaaaa") != ports.ObservationPending })()
	if calls() > 0 {
		t.Error("yt-dlp was started for an archived video")
	}
}

// Its looks at videos keep the pause between two videos.
func TestObserverKeepsTheConfiguredPause(t *testing.T) {
	cfg := config.Default()
	cfg.RateLimit.SleepRequests, cfg.RateLimit.SleepMin, cfg.RateLimit.SleepMax = 0, config.Duration(time.Hour), config.Duration(time.Hour)
	observe, _, calls := watchingServer(t, cfg, "bbbbbbbbbbb", "ccccccccccc")
	stop := runUntil(t, observe, func() bool { return calls() > 0 })
	time.Sleep(time.Second)
	stop()
	if looks := calls(); looks != 1 {
		t.Errorf("%d looks within a second, although an hour has to lie between two videos", looks)
	}
}

// The default pause of one second between requests also holds between two runs.
func TestRunsKeepTheConfiguredPause(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	silentYtDlp(t, w, paths)
	yt, err := w.newYtDlp(t.Context(), config.Default(), paths, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = yt.Probe(t.Context(), heldLink, domain.FetchOptions{})
	started := time.Now()
	_, _ = yt.Probe(t.Context(), heldLink, domain.FetchOptions{})
	if took := time.Since(started); took < time.Second {
		t.Errorf("two runs for one site were %s apart", took)
	}
}
