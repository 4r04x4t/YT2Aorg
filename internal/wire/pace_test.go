package wire

import (
	"context"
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
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// rate_limit.sleep_requests lies between all runs of yt-dlp for one site, whoever asks:
// here the server works on a job while a watched source of the same site is due.
func TestPauseBetweenAllRunsForOneSite(t *testing.T) {
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Query().Has("check_auth"):
			_, _ = w.Write([]byte(`{"authorized":true,"username":"u"}`))
		case strings.HasPrefix(r.URL.Path, "/metadata/"):
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{"response":{"numFound":0,"start":0,"docs":[]}}`))
		}
	}))
	t.Cleanup(remote.Close)
	sys, _ := testSystem(t)
	getenv := sys.Getenv
	sys.Getenv = func(key string) string {
		if key == "IA_ACCESS_KEY_ID" || key == "IA_SECRET_ACCESS_KEY" {
			return "test-key"
		}
		return getenv(key)
	}
	sys.Now = time.Now
	sys.ArchiveOptions = []iarchive.Option{iarchive.WithArchiveURL(remote.URL), iarchive.WithS3URL(remote.URL), iarchive.WithHTTPClient(remote.Client())}
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	runs := filepath.Join(t.TempDir(), "runs")
	script := "#!/bin/sh\n[ \"$1\" = --version ] && { echo 2026.12.12; exit; }\n" +
		`for last; do :; done; echo "$(date +%s%3N) $last" >> ` + runs + "\n" +
		`case $last in */list) echo '{"_type":"playlist","entries":[{"_type":"url","id":"b","url":"https://a.example/b"}]}';; *) echo 'ERROR: try later' >&2; exit 1;; esac` + "\n"
	if err := os.WriteFile(filepath.Join(w.tools(paths).BinDir(), "yt-dlp"), []byte(script), 0o700); err != nil { // #nosec G306 -- an executable script
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	cfg := config.Default()
	cfg.RateLimit.SleepRequests = config.Duration(3 * time.Second)
	cfg.RateLimit.SleepMin, cfg.RateLimit.SleepMax = 0, 0
	logs := &lockedLog{}
	components, closer, err := w.buildDefaultServer(t.Context(), cfg, paths, slog.New(slog.NewTextHandler(logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closer.Close() }()
	store := closer.(*sqlstore.Store)
	if err := store.UpsertChannel(t.Context(), domain.Channel{ID: "generic:list", URL: "https://a.example/list", Collection: "c", Auto: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Enqueue(t.Context(), domain.Job{URL: "https://a.example/v", Options: domain.JobOptions{Collection: "c"}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_ = runServerComponents(ctx, components)
	raw, _ := os.ReadFile(runs) // #nosec G304 -- a file of this test
	t.Logf("start of each yt-dlp run for a.example (ms):\n%s", raw)
	var last time.Time
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		ms, _, _ := strings.Cut(line, " ")
		var n int64
		for _, c := range ms {
			n = n*10 + int64(c-'0')
		}
		at := time.UnixMilli(n)
		if !last.IsZero() && at.Sub(last) < 2900*time.Millisecond {
			t.Errorf("a run began %s after the one before it, want sleep_requests (3s): %s", at.Sub(last), line)
		}
		last = at
	}
}
