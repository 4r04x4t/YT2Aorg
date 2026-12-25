//go:build journeys && linux

package journeys

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	accessKey = "JOURNEYACCESSKEY"
	secretKey = "journey-secret-key"
	botToken  = "123456:journey-bot-token"
	// collection is one that the user of the journeys may write to.
	collection = "journeys_collection"
	userName   = "erika"
)

// world is everything one journey sees: a computer with a home directory, and
// the services on the internet.
type world struct {
	t        *testing.T
	dir      string // files of the test itself
	kit      string // the program and the media files
	home     string // the user's home directory, on a disk of its own
	archive  *archive
	site     *site
	twitch   *twitchSite
	telegram *telegram
	github   *github
	programs []*process

	// always are lines of config.yaml that every journey step keeps.
	always []string
	// networkRight lets the program run as root of the sandbox, because only root of it may
	// make network devices there.
	networkRight bool

	mu     sync.Mutex
	strays []string
	// visits counts the requests to each host by the address they came from.
	visits map[string]map[string]int
}

// newWorld starts the services and gives the user a disk with 4 GB.
func newWorld(t *testing.T) *world {
	t.Helper()
	dir := os.Getenv(sandboxEnv)
	w := &world{t: t, dir: dir, kit: os.Getenv(kitEnv), home: filepath.Join(dir, "home", userName)}
	w.mountHome("4g")
	w.archive = newArchive()
	w.site = newSite(filepath.Join(w.kit, mediaDir))
	w.twitch = newTwitchSite(filepath.Join(w.kit, mediaDir))
	w.telegram = newTelegram()
	w.github = &github{kit: w.kit}
	w.installPlugin()
	w.serve()
	t.Cleanup(func() {
		for _, stray := range w.strayRequests() {
			t.Errorf("a program asked for something no journey expects: %s", stray)
		}
		if t.Failed() {
			w.logPrograms()
			t.Logf("archive.org saw:\n  %s", strings.Join(w.archive.history(), "\n  "))
			t.Logf("the video sites saw:\n  %s", strings.Join(append(w.site.history(), w.twitch.history()...), "\n  "))
		}
	})
	return w
}

// mountHome puts a new empty disk of the given size at the home directory.
func (w *world) mountHome(size string) {
	w.t.Helper()
	if err := os.MkdirAll(w.home, 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := unix.Mount("home", w.home, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=0700,size="+size); err != nil {
		w.t.Fatalf("mount a disk of %s: %v", size, err)
	}
}

// resizeHome changes the size of the user's disk and keeps its files.
func (w *world) resizeHome(size string) {
	w.t.Helper()
	if err := unix.Mount("home", w.home, "tmpfs", unix.MS_REMOUNT|unix.MS_NOSUID|unix.MS_NODEV, "size="+size); err != nil {
		w.t.Fatalf("resize the disk to %s: %v", size, err)
	}
}

// serve answers on the HTTPS port for every host of the fake internet.
func (w *world) serve() {
	w.t.Helper()
	certificate, err := serverCertificate(w.dir)
	if err != nil {
		w.t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(archiveHost+"/", http.HandlerFunc(w.archive.serveAPI))
	mux.Handle(s3Host+"/", http.HandlerFunc(w.archive.serveS3))
	mux.Handle(telegramHost+"/", w.telegram)
	for _, host := range []string{githubHost, rawHost, apiHost, codeHost} {
		mux.Handle(host+"/", w.github)
	}
	for _, host := range []string{youtubeHost, mediaHost, imageHost, siteHost} {
		mux.Handle(host+"/", w.site)
	}
	for _, host := range twitchHosts() {
		mux.Handle(host+"/", w.twitch)
	}
	mux.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		w.stray(r.Method + " " + r.Host + r.URL.Path)
		http.NotFound(rw, r)
	})
	server := &http.Server{
		Handler:           w.noted(mux),
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12},
		TLSNextProto:      map[string]func(*http.Server, *tls.Conn, http.Handler){}, // HTTP/1.1, like IA-S3
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          log.New(strayTLS{w}, "", 0),
	}
	for _, address := range []string{"127.0.0.1", publicAddress} {
		listener, err := net.Listen("tcp", address+":443")
		if err != nil {
			w.t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- server.ServeTLS(listener, "", "") }()
		w.t.Cleanup(func() {
			_ = server.Close()
			if err := <-done; !errors.Is(err, http.ErrServerClosed) {
				w.t.Errorf("the fake internet stopped: %v", err)
			}
		})
	}
}

// noted counts who asks for what before next answers.
func (w *world) noted(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		from, _, _ := net.SplitHostPort(r.RemoteAddr)
		w.mu.Lock()
		if w.visits == nil {
			w.visits = map[string]map[string]int{}
		}
		if w.visits[r.Host] == nil {
			w.visits[r.Host] = map[string]int{}
		}
		w.visits[r.Host][from]++
		w.mu.Unlock()
		next.ServeHTTP(rw, r)
	})
}

// strayTLS turns connections that never became a request into a test error
// when the certificate was refused; that would hide everything else.
type strayTLS struct{ w *world }

func (s strayTLS) Write(line []byte) (int, error) {
	if strings.Contains(string(line), "certificate") {
		s.w.stray("TLS: " + strings.TrimSpace(string(line)))
	}
	return len(line), nil
}

func (w *world) stray(what string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.strays = append(w.strays, what)
}

func (w *world) strayRequests() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.strays...)
}

// configDir and workDir are where yt2aorg keeps its files by default.
func (w *world) configDir() string { return filepath.Join(w.home, ".config", "yt2aorg") }
func (w *world) workDir() string   { return filepath.Join(w.home, ".cache", "yt2aorg", "work") }

// writeConfig writes config.yaml as the user would.
func (w *world) writeConfig(lines ...string) {
	w.t.Helper()
	if err := os.MkdirAll(w.configDir(), 0o700); err != nil {
		w.t.Fatal(err)
	}
	content := strings.Join(append(slices.Clone(lines), w.always...), "\n") + "\n"
	if err := os.WriteFile(filepath.Join(w.configDir(), "config.yaml"), []byte(content), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// saveKeys stores archive.org keys where `yt2aorg setup` puts them.
func (w *world) saveKeys(secret string) {
	w.t.Helper()
	dir := filepath.Join(w.home, ".config", "internetarchive")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	content := "[s3]\naccess = " + accessKey + "\nsecret = " + secret + "\n"
	if err := os.WriteFile(filepath.Join(dir, "ia.ini"), []byte(content), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// downloads lists the video files that are in the work directory now.
func (w *world) downloads() []string {
	var files []string
	_ = filepath.WalkDir(w.workDir(), func(path string, d fs.DirEntry, err error) error {
		// Files come and go while the program works.
		if err == nil && d.Type().IsRegular() && isMedia(d.Name()) {
			files = append(files, path)
		}
		return nil
	})
	return files
}

// leftovers lists everything below the work directory.
func (w *world) leftovers() []string {
	var files []string
	_ = filepath.WalkDir(w.workDir(), func(path string, _ fs.DirEntry, err error) error {
		if err == nil && path != w.workDir() {
			files = append(files, strings.TrimPrefix(path, w.workDir()+"/"))
		}
		return nil
	})
	return files
}

// isMedia reports whether name is a video or audio file, finished or not.
func isMedia(name string) bool {
	name = strings.TrimSuffix(strings.TrimSuffix(name, ".part"), ".ytdl")
	switch filepath.Ext(name) {
	case ".mp4", ".m4a", ".mkv", ".webm":
		return true
	}
	return false
}

// eventually waits until check returns nil.
func (w *world) eventually(limit time.Duration, what string, check func() error) {
	w.t.Helper()
	deadline := time.Now().Add(limit)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("%s: not within %s: %v", what, limit, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// defect checks something that a user may expect and that is known not to work
// yet. The journey goes on while the defect is there. Once it is fixed the
// test fails, so that somebody removes the mark and keeps the check.
//
//nolint:unused // for the next defect, see README.md; none is known at the moment
func (w *world) defect(name, reason string, check func() error) {
	w.t.Helper()
	err := check()
	if err == nil {
		w.t.Errorf("KNOWN DEFECT FIXED: %s now works. Replace w.defect by an ordinary check. It was: %s", name, reason)
		return
	}
	w.t.Logf("KNOWN DEFECT %s: %s\n  today: %v", name, reason, err)
	if err := os.WriteFile(filepath.Join(w.kit, defectDir, name), nil, 0o600); err != nil {
		w.t.Error(err)
	}
}

// expect fails the journey when text lacks one of the parts.
func (w *world) expect(what, text string, parts ...string) {
	w.t.Helper()
	if err := contains(text, parts...); err != nil {
		w.t.Errorf("%s: %v", what, err)
	}
}

func contains(text string, parts ...string) error {
	for _, part := range parts {
		if !strings.Contains(text, part) {
			return fmt.Errorf("%q is missing in:\n%s", part, text)
		}
	}
	return nil
}
