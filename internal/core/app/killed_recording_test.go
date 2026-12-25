package app

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// recorderEnv makes the test binary record one live stream and nothing else.
const recorderEnv = "YT2AORG_TEST_RECORDER"

// recordingConfig describes one server process that records a stream.
type recordingConfig struct {
	Site     string
	Cert     []byte
	DB, Work string
	Clock    time.Time
	// Segments are recorded by this process; without any the stream is over.
	Segments []string
	Resend   time.Time
}

// recordOnce runs the live job of cfg like a new server process.
func recordOnce(t *testing.T, cfg recordingConfig) Result {
	t.Helper()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cfg.Cert) {
		t.Fatal("no certificate")
	}
	client, err := iarchive.New(iarchive.Credentials{AccessKey: "test-access", SecretKey: "test-secret"},
		iarchive.WithArchiveURL(cfg.Site), iarchive.WithS3URL(cfg.Site), iarchive.WithIdentifier(testIdentifier),
		iarchive.WithHTTPClient(&http.Client{Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, ExpectContinueTimeout: time.Minute}}),
		iarchive.WithRetry(iarchive.RetryPolicy{MaxAttempts: 1}),
		iarchive.WithVerifyPolling(time.Millisecond, 20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := newDetailsBench(t, detailsAnswer{info: livePageOf(t, "End", "public", "was_live"), picture: "end"})
	b.store, err = sqlstore.Open(t.Context(), cfg.DB, sqlstore.WithNow(b.now), sqlstore.WithoutFlush())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.store.Close() }()
	if b.job, err = b.store.Enqueue(t.Context(), b.job); err != nil {
		t.Fatal(err)
	}
	b.job.Options.Resend = cfg.Resend // what a retry by hand notes
	b.work, b.clock, b.tries = cfg.Work, cfg.Clock, 1
	b.recorder.plays(segments(cfg.Segments...))
	if len(cfg.Segments) == 0 {
		b.site.then(answer("public", "was_live"))
	}
	adjust := b.adjust
	b.adjust = func(a *LiveArchiver) { adjust(a); a.Archive = client }
	return b.run(Options{Collection: "c"})
}

// TestRecordingWorker is not a test: it is the server process that the test below
// starts and kills.
func TestRecordingWorker(t *testing.T) {
	raw := os.Getenv(recorderEnv)
	if raw == "" {
		t.Skip("runs only as a child process of the recovery tests")
	}
	var cfg recordingConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	recordOnce(t, cfg)
}

// killedRecording is a recording whose server was killed while archive.org held a file.
type killedRecording struct {
	t     *testing.T
	site  *archiveSite
	cfg   recordingConfig
	again func() int
}

func killRecording(t *testing.T, held *heldUpload) *killedRecording {
	t.Helper()
	site := newArchiveSite(t)
	cfg := recordingConfig{
		Site: site.server.URL, Cert: site.certificate(), DB: t.TempDir() + "/jobs.sqlite", Work: t.TempDir(),
		Clock: recoveryStart, Segments: []string{"one", "two"},
	}
	site.hold(held)
	command, output := childProcess(t, "TestRecordingWorker", recorderEnv, cfg)
	killDuring(t, command, output, held)
	cfg.Segments = nil // the stream is over when the server is back
	return &killedRecording{t: t, site: site, cfg: cfg, again: countAgain(site, held)}
}

// after runs the job once more when so much time has passed.
func (k *killedRecording) after(wait time.Duration) Result {
	k.t.Helper()
	k.cfg.Clock = k.cfg.Clock.Add(wait)
	k.site.setClock(k.cfg.Clock)
	return recordOnce(k.t, k.cfg)
}

// requireDone runs the job until it is done, and wants each of these files in the item
// after one upload that archive.org took.
func (k *killedRecording) requireDone(names []string) {
	k.t.Helper()
	result := k.after(24 * time.Hour)
	for range 3 { // a file is listed some time after it was sent
		if result.Status != StatusDone {
			result = k.after(24 * time.Hour)
		}
	}
	if result.Status != StatusDone {
		k.t.Fatalf("result = %s, %v", result.Status, result.Err)
	}
	for _, name := range names {
		taken := 0
		for _, put := range k.site.uploads() {
			if strings.HasSuffix(put, "/"+name) {
				taken++
			}
		}
		if taken != 1 {
			k.t.Errorf("archive.org took %s %d times: %v", name, taken, k.site.uploads())
		}
	}
}

// The server is killed when archive.org has a whole segment, or a whole side file of a
// recording, and has not answered yet. Like a video, it is not sent again by itself.
func TestKilledAfterAWholeFileOfARecordingWasSent(t *testing.T) {
	t.Parallel()
	first, all := []string{"live1-000001.mkv", "live1.info.json"}, []string{"live1-000001.mkv", "live1-000002.mkv", "live1.info.json"}
	for suffix, names := range map[string][]string{
		"-000001.mkv": first, // the recording ended with it
		"-000002.mkv": all,
		".info.json":  all,
	} {
		t.Run(suffix+" is listed later", func(t *testing.T) {
			t.Parallel()
			k := killRecording(t, &heldUpload{suffix: suffix, keep: true})
			k.site.configure(func(s *archiveSite) { s.lag = 5 * time.Hour })
			if result := k.after(3 * time.Hour); result.Status == StatusDone {
				t.Fatal("done before the file is listed")
			}
			k.requireDone(names)
			if k.again() != 0 {
				t.Errorf("sent %d times again", k.again())
			}
		})
		t.Run(suffix+" is never listed", func(t *testing.T) {
			t.Parallel()
			k := killRecording(t, &heldUpload{suffix: suffix})
			k.after(3 * time.Hour)
			result := k.after(liveListingTime)
			if result.Status != StatusBlocked || !errors.Is(result.Err, domain.ErrUploadUnlisted) || k.again() != 0 {
				t.Fatalf("result = %s, %v; sent %d times again", result.Status, result.Err, k.again())
			}
			k.cfg.Resend = k.cfg.Clock
			k.requireDone(names)
		})
	}
}
