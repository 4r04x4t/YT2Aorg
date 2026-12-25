package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	recoveryItem  = "youtube-aaaaaaaaaaa"
	recoveryVideo = "aaaaaaaaaaa"
	recoveryLease = 2 * time.Minute
	// recoveryWorkerEnv makes the test binary run one worker and nothing else.
	recoveryWorkerEnv = "YT2AORG_TEST_RECOVERY_WORKER"
)

var recoveryStart = time.Date(2026, time.December, 23, 9, 0, 0, 0, time.UTC)

// workerConfig describes one server process with one worker.
type workerConfig struct {
	// Closed is who may see the video when that is not everybody. ClosedLate means
	// that only the download says so.
	Closed     string
	ClosedLate bool
	Site       string
	Cert       []byte
	DB         string
	Work       string
	Clock      time.Time
	// Extensions of the video and the thumbnail that the site delivers now.
	Media, Image string
	// Separate keeps video and audio apart, as `streams: separate` does.
	Separate bool
	// Subtitles is the number of additional side files.
	Subtitles int
	// Talk makes the page announce comments and a chat replay.
	Talk bool
	// Attempts is how often a job may fail; 0 means three times.
	Attempts int
	// KillAt ends the process with SIGKILL at this step; 0 never does.
	KillAt int64
	// Padding makes the video longer by so many bytes, so that a connection cannot
	// swallow it at once.
	Padding int
}

// steps counts what a worker does to the job store, the archive and the disk.
type steps struct {
	count atomic.Int64
	at    int64
	reach func()
}

func (s *steps) step() {
	if s.count.Add(1) == s.at {
		s.reach()
	}
}

func killThisProcess() {
	process, err := os.FindProcess(os.Getpid())
	if err == nil {
		err = process.Kill()
	}
	if err != nil {
		panic(err)
	}
	select {}
}

// steppedStore and steppedTransport take a step before and after every effect.
type steppedStore struct {
	ports.JobStore
	*steps
}

func (s steppedStore) Lease(ctx context.Context, owner string, ttl time.Duration, filter ...ports.LeaseFilter) (domain.Job, bool, error) {
	s.step()
	defer s.step()
	return s.JobStore.Lease(ctx, owner, ttl, filter...)
}

func (s steppedStore) Update(ctx context.Context, job domain.Job) error {
	s.step()
	defer s.step()
	return s.JobStore.Update(ctx, job)
}

func (s steppedStore) Complete(ctx context.Context, job domain.Job) error {
	s.step()
	defer s.step()
	return s.JobStore.Complete(ctx, job)
}

func (s steppedStore) Fail(ctx context.Context, job domain.Job, retryAt time.Time) error {
	s.step()
	defer s.step()
	return s.JobStore.Fail(ctx, job, retryAt)
}

func (s steppedStore) Defer(ctx context.Context, job domain.Job, notBefore time.Time) error {
	s.step()
	defer s.step()
	return s.JobStore.Defer(ctx, job, notBefore)
}

type steppedTransport struct {
	next http.RoundTripper
	*steps
}

func (t steppedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	t.step()
	defer t.step()
	return t.next.RoundTrip(r)
}

// recoveryItems keeps the info.json as it is, so that every attempt has one of
// its own like with real metadata.
type recoveryItems struct{ fakeItems }

func (recoveryItems) Scrub(raw []byte) ([]byte, error) { return raw, nil }

// recoverySource is a site with one video. Every download has other bytes, as
// after a new encoding, and its info.json names the media file it belongs to.
type recoverySource struct {
	workerConfig
	*steps
	// gone, when set, is the answer to every question about the video. Listing a
	// link already asks for the video itself.
	gone error
	// requests counts the questions to the site, downloads included.
	requests, downloads *atomic.Int64
	onDownload          func()
}

func (s recoverySource) Entries(_ context.Context, url string, _ domain.FetchOptions) ([]ports.Entry, error) {
	s.requests.Add(1)
	if s.gone != nil {
		return nil, s.gone
	}
	return []ports.Entry{{ID: recoveryVideo, Extractor: "youtube", URL: url, Title: "title"}}, nil
}

func (s recoverySource) Probe(context.Context, string, domain.FetchOptions) (domain.Info, error) {
	s.requests.Add(1)
	if s.gone != nil {
		return domain.Info{}, s.gone
	}
	return s.info("probe")
}

func (s recoverySource) info(attempt string) (domain.Info, error) {
	page := map[string]any{
		"id": recoveryVideo, "extractor": "youtube", "webpage_url": videoURL, "title": "title",
		"availability": s.availability(attempt), "channel_id": testChannel, "filesize": 10, "attempt": attempt, "ext": strings.TrimPrefix(s.Media, "."),
	}
	if s.Talk {
		page["comment_count"], page["subtitles"] = 3, map[string]any{"live_chat": []any{map[string]any{"url": videoURL}}}
	}
	raw, err := json.Marshal(page)
	if err != nil {
		return domain.Info{}, err
	}
	return domain.ParseInfo(raw)
}

// availability is what the page says about who may see the video.
func (s recoverySource) availability(attempt string) string {
	if s.Closed == "" || s.ClosedLate && attempt == "probe" {
		return "public"
	}
	return s.Closed
}

func (s recoverySource) Download(_ context.Context, _, dir string, _ domain.FetchOptions) (ports.Download, error) {
	s.step()
	defer s.step()
	s.requests.Add(1)
	if s.gone != nil {
		return ports.Download{}, s.gone
	}
	if s.onDownload != nil {
		s.onDownload()
	}
	s.downloads.Add(1)
	attempt := rand.Text()
	info, err := s.info(attempt)
	if err != nil {
		return ports.Download{}, err
	}
	contents := map[string]string{
		".description": "the same for everybody",
		".info.json":   string(info.Raw),
		s.Image:        "thumbnail",
	}
	if s.Separate {
		contents[".f1"+s.Media], contents[".f2.m4a"] = "video "+attempt, "audio "+attempt
	} else {
		contents[s.Media] = "video " + attempt + strings.Repeat(" ", s.Padding)
	}
	for i := range s.Subtitles {
		contents[fmt.Sprintf(".x%d.vtt", i)] = "WEBVTT"
	}
	download := ports.Download{Info: info}
	// By name, as yt-dlp's files are listed.
	for _, suffix := range slices.Sorted(maps.Keys(contents)) {
		content := contents[suffix]
		file := domain.File{Name: recoveryVideo + suffix, Size: int64(len(content))}
		file.Path = filepath.Join(dir, file.Name)
		if err := os.WriteFile(file.Path, []byte(content), 0o600); err != nil {
			return ports.Download{}, err
		}
		download.Files = append(download.Files, file)
	}
	return download, nil
}

// worker is a dispatcher with the real archiver, archive client and job store.
type worker struct {
	*Dispatcher
	store    *sqlstore.Store
	steps    *steps
	archiver *Archiver
	// source may be replaced before the first job.
	source *recoverySource
}

func newWorker(cfg workerConfig, reach func()) (*worker, error) {
	counter := &steps{at: cfg.KillAt, reach: reach}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cfg.Cert) {
		return nil, errors.New("no certificate")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		// Like the program's own: a file waits for the answer to its headers.
		ExpectContinueTimeout: time.Minute}
	client, err := iarchive.New(iarchive.Credentials{AccessKey: "test-access", SecretKey: "test-secret"},
		iarchive.WithArchiveURL(cfg.Site), iarchive.WithS3URL(cfg.Site), iarchive.WithIdentifier(testIdentifier),
		iarchive.WithHTTPClient(&http.Client{Transport: steppedTransport{next: transport, steps: counter}}),
		iarchive.WithRetry(iarchive.RetryPolicy{MaxAttempts: 1}),
		iarchive.WithVerifyPolling(time.Millisecond, 100*time.Millisecond))
	if err != nil {
		return nil, err
	}
	started := time.Now()
	now := func() time.Time { return cfg.Clock.Add(time.Since(started)) }
	store, err := sqlstore.Open(context.Background(), cfg.DB, sqlstore.WithNow(now), sqlstore.WithoutFlush())
	if err != nil {
		return nil, err
	}
	w := &worker{store: store, steps: counter}
	w.source = &recoverySource{workerConfig: cfg, steps: counter, requests: &atomic.Int64{}, downloads: &atomic.Int64{}}
	archiver := &Archiver{Resolver: w.source, Downloader: w.source, Store: client,
		Disk: fakeDisk{free: 1 << 40}, Items: recoveryItems{}, WorkDir: cfg.Work}
	w.archiver = archiver
	w.Dispatcher = &Dispatcher{
		Store: steppedStore{JobStore: store, steps: counter}, Owner: rand.Text(),
		LeaseTTL: recoveryLease, HeartbeatEvery: time.Hour, MaxAttempts: positive(cfg.Attempts, 3), Now: now,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return archiver, nil
		},
	}
	return w, nil
}

func positive(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}

// TestRecoveryWorker is not a test: it is the server process that the recovery
// tests start and kill.
func TestRecoveryWorker(t *testing.T) {
	raw := os.Getenv(recoveryWorkerEnv)
	if raw == "" {
		t.Skip("runs only as a child process of the recovery tests")
	}
	var cfg workerConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	w, err := newWorker(cfg, killThisProcess)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.DispatchNext(t.Context()); err != nil {
		t.Fatal(err)
	}
	fmt.Printf("steps=%d\n", w.steps.count.Load())
}

// childProcess prepares a run of this test binary in which only the test with this
// name does anything. It finds cfg in the variable env.
func childProcess(t *testing.T, test, env string, cfg any) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+test+"$", "-test.count=1") // #nosec G204 G702 -- this test binary
	command.Env = append(os.Environ(), env+"="+string(raw))
	output := &bytes.Buffer{}
	command.Stdout, command.Stderr = output, output
	return command, output
}

// runUntilKilled runs one server process and returns how many steps it took;
// killed is true when it ended at cfg.KillAt.
func runUntilKilled(t *testing.T, cfg workerConfig) (count int64, killed bool) {
	t.Helper()
	command, output := childProcess(t, "TestRecoveryWorker", recoveryWorkerEnv, cfg)
	err := command.Run()
	_, rest, finished := strings.Cut(output.String(), "steps=")
	if !finished {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || strings.Contains(output.String(), "FAIL") {
			t.Fatalf("worker: %v\n%s", err, output.String())
		}
		return 0, true
	}
	line, _, _ := strings.Cut(rest, "\n")
	if count, err = strconv.ParseInt(strings.TrimSpace(line), 10, 64); err != nil {
		t.Fatalf("worker output: %s", output.String())
	}
	return count, false
}
