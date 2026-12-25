package ytdlp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// lentFiles hands out login sessions as ports.SessionFiles describes.
type lentFiles struct {
	content string
	err     error

	mu       sync.Mutex
	dir      string
	refs     []domain.SessionRef
	returned []string
	open     int
}

func (l *lentFiles) Open(_ context.Context, ref domain.SessionRef) (string, func(), error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return "", nil, l.err
	}
	dir, err := os.MkdirTemp(l.dir, "login-*")
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, "cookies.txt")
	if err := os.WriteFile(path, []byte(l.content), 0o600); err != nil {
		return "", nil, err
	}
	l.refs, l.open = append(l.refs, ref), l.open+1
	return path, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		raw, _ := os.ReadFile(path) //nolint:gosec // G304: made above
		l.returned, l.open = append(l.returned, string(raw)), l.open-1
		_ = os.RemoveAll(dir)
	}, nil
}

// TestStoredSession: a login session reaches yt-dlp as a private file that
// yt-dlp may rewrite, and comes back when the call has ended.
func TestStoredSession(t *testing.T) {
	ref := domain.SessionRef{ID: "s1", Owner: domain.OwnerOf(7)}
	calls := map[string]func(*Runner, domain.FetchOptions) error{
		"entries": func(r *Runner, opts domain.FetchOptions) error {
			_, err := r.Entries(t.Context(), "https://www.youtube.com/@jawed", opts)
			return err
		},
		"probe": func(r *Runner, opts domain.FetchOptions) error {
			_, err := r.Probe(t.Context(), videoURL, opts)
			return err
		},
		"download": func(r *Runner, opts domain.FetchOptions) error {
			_, err := r.Download(t.Context(), videoURL, t.TempDir(), opts)
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			lent := &lentFiles{content: testCookies, dir: t.TempDir()}
			r, fake := newFake(t, fakeConfig{Default: sessionResponse(name)}, Options{Sessions: lent})
			// The session takes the place of the operator's file.
			if err := call(r, domain.FetchOptions{Session: ref, CookiesFile: "/config/cookies.txt"}); err != nil {
				t.Fatal(err)
			}
			if len(lent.refs) != 1 || lent.refs[0] != ref || lent.open != 0 {
				t.Fatalf("sessions %v, %d still open", lent.refs, lent.open)
			}
			if lent.returned[0] != "# saved by yt-dlp\n" {
				t.Errorf("returned %q, want the file yt-dlp left", lent.returned[0])
			}
			args := fake.calls()[0]
			if slices.Contains(args, "/config/cookies.txt") || strings.Contains(strings.Join(args, " "), "marker") {
				t.Errorf("arguments %q", args)
			}
			if count := strings.Count(strings.Join(args, " "), "--cookies"); count != 1 {
				t.Errorf("%d cookie files were named", count)
			}
		})
	}
}

func TestStoredSessionProblems(t *testing.T) {
	opts := domain.FetchOptions{Session: domain.SessionRef{ID: "s1", Owner: domain.OwnerOf(7)}}
	t.Run("it is gone", func(t *testing.T) {
		r, fake := newFake(t, fakeConfig{Default: sessionResponse("probe")}, Options{Sessions: &lentFiles{err: domain.ErrSessionNotFound}})
		if _, err := r.Probe(t.Context(), videoURL, opts); !errors.Is(err, domain.ErrSessionNotFound) {
			t.Errorf("err = %v", err)
		}
		if _, err := os.Stat(fake.log); err == nil {
			t.Error("yt-dlp ran without the session")
		}
	})
	t.Run("sessions are not available", func(t *testing.T) {
		r, _ := newFake(t, fakeConfig{Default: sessionResponse("probe")}, Options{})
		if _, err := r.Probe(t.Context(), videoURL, opts); !errors.Is(err, domain.ErrSessionNotFound) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("yt-dlp repeats a cookie", func(t *testing.T) {
		const secret = "long-cookie-value"
		lent := &lentFiles{content: ".example.com\tTRUE\t/\tTRUE\t0\tSID\t" + secret + "\n.example.com\tTRUE\t/\tTRUE\t0\tlang\ten\n", dir: t.TempDir()}
		r, _ := newFake(t, fakeConfig{Default: fakeResponse{Exit: 1, Stderr: "ERROR: [x] 1: bad token " + secret + " when asked"}}, Options{Sessions: lent})
		_, err := r.Probe(t.Context(), videoURL, opts)
		if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "when asked") {
			t.Errorf("err = %v", err)
		}
		if lent.open != 0 || len(lent.returned) == 0 {
			t.Error("the file was not given back after a failure")
		}
	})
}

func TestRecordWithAStoredSession(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 5}}, []fakeRun{{Fragments: 5}})
	lent := &lentFiles{content: testCookies, dir: t.TempDir()}
	setup.options.Sessions = lent
	setup.request.Fetch = domain.FetchOptions{Session: domain.SessionRef{ID: "s1", Owner: domain.OwnerOf(7)}}
	setup.mustRecord()
	calls := setup.calls("yt-dlp")
	if lent.open != 0 || len(lent.returned) != len(lent.refs) || len(lent.refs) < len(calls) {
		t.Errorf("%d processes, %d files lent, %d returned", len(calls), len(lent.refs), len(lent.returned))
	}
	seen := map[string]bool{}
	for _, call := range calls {
		path := argValue(call.Args, "--cookies")
		if path == "" || seen[path] {
			t.Errorf("cookie file %q is missing or shared", path)
		}
		seen[path] = true
	}
}

func TestRecordRefusesToExposeAStoredSession(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	lent := &lentFiles{content: ".media.test\tTRUE\t/\tTRUE\t0\tsid\tsecret\n", dir: t.TempDir()}
	setup.options.Sessions = lent
	setup.request.Fetch.Session = domain.SessionRef{ID: "s1", Owner: domain.OwnerOf(7)}
	format := liveFormat{ID: "hls", Protocol: "m3u8_native", Video: "avc1", Audio: "mp4a", Cookies: "sid=secret; Domain=.media.test; Path=/"}
	setup.site.Formats = map[string]fakeFormat{exactFormat("hls"): {Kinds: []string{"video", "audio"}, Fragment: 2, Runs: []fakeRun{{Fragments: 4}}}}
	setup.site.Probes = []fakeProbe{{Status: "is_live", Formats: []liveFormat{format}}}
	if _, err := setup.record(t.Context()); err == nil {
		t.Error("the login would be visible to every local user")
	}
	if len(setup.downloads()) != 0 || lent.open != 0 {
		t.Errorf("%d downloads, %d files still open", len(setup.downloads()), lent.open)
	}
}

// TestLoginStaysOutOfFFmpegArguments: yt-dlp gives cookies to ffmpeg as an
// argument, which every local user can read.
func TestLoginStaysOutOfFFmpegArguments(t *testing.T) {
	const handOver = "WARNING: [hlsnative] Unsupported features have been detected; extraction will be delegated to ffmpeg\n"
	ref := domain.SessionRef{ID: "s1", Owner: domain.OwnerOf(7)}
	for _, tt := range []struct {
		name string
		opts domain.FetchOptions
		stop bool
	}{
		{"stored session", domain.FetchOptions{Session: ref}, true},
		{"cookies file", domain.FetchOptions{CookiesFile: writeCookies(t)}, true},
		{"no login", domain.FetchOptions{}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			response := sessionResponse("download")
			response.Stderr = handOver
			if tt.stop {
				response.Sleep = "30s"
			}
			r, fake := newFake(t, fakeConfig{Default: response}, Options{Sessions: &lentFiles{content: testCookies, dir: t.TempDir()}})
			began := time.Now()
			_, err := r.Download(t.Context(), videoURL, t.TempDir(), tt.opts)
			if errors.Is(err, domain.ErrLoginExposed) != tt.stop || !tt.stop && err != nil {
				t.Errorf("err = %v", err)
			}
			if time.Since(began) > 20*time.Second {
				t.Error("yt-dlp was not stopped")
			}
			native := strings.Contains(strings.Join(fake.calls()[0], " "), "--downloader m3u8:native")
			if native != tt.stop {
				t.Errorf("native download of HLS: %t, want %t", native, tt.stop)
			}
		})
	}
}
