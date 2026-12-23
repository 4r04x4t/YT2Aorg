package iarchive

import (
	"context"
	"crypto/md5" // #nosec G501 -- test checksums
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func md5hex(s string) string {
	sum := md5.Sum([]byte(s)) // #nosec G401 -- test checksums
	return hex.EncodeToString(sum[:])
}

// filesDoc renders a Metadata API document listing name → content.
func filesDoc(entries ...[3]string) string {
	var parts []string
	for _, e := range entries {
		parts = append(parts, fmt.Sprintf(`{"name":%q,"size":%q,"md5":%q,"source":"original"}`, e[0], e[1], e[2]))
	}
	return `{"metadata":{"identifier":"youtube-jNQXAC9IVRw"},"files":[` + strings.Join(parts, ",") + `,{"name":"youtube-jNQXAC9IVRw_files.xml","format":"Metadata"}]}`
}

// stopAfter returns a sleep function that fails with DeadlineExceeded on
// call n+1, emulating the verify timeout without waiting.
func stopAfter(n int, calls *[]time.Duration) func(context.Context, time.Duration) error {
	return func(ctx context.Context, d time.Duration) error {
		*calls = append(*calls, d)
		if len(*calls) > n {
			return context.DeadlineExceeded
		}
		return ctx.Err()
	}
}

func TestVerify(t *testing.T) {
	video, info := strings.Repeat("v", 100), `{"id":"x"}`
	item := testItem(t, map[string]string{"a.webm": video, "a.info.json": info}, "a.webm", "a.info.json")
	complete := filesDoc(
		[3]string{"a.webm", "100", md5hex(video)},
		[3]string{"a.info.json", fmt.Sprint(len(info)), md5hex(info)},
	)
	duplicate := filesDoc(
		[3]string{"a.webm", "100", md5hex("other")},
		[3]string{"a.webm", "100", md5hex(video)},
		[3]string{"a.info.json", fmt.Sprint(len(info)), md5hex(info)},
	)
	tests := []struct {
		name      string
		docs      []string // returned by successive polls; the last repeats
		wantErr   bool
		wantSleep int
		wantInErr string
	}{
		{name: "complete at once", docs: []string{complete}},
		{name: "item appears after two polls", docs: []string{"{}", filesDoc([3]string{"a.webm", "100", md5hex(video)}), complete}, wantSleep: 2},
		{name: "duplicate entries resolve", docs: []string{duplicate, complete}, wantSleep: 1},
		{name: "duplicate entries remain", docs: []string{duplicate}, wantErr: true, wantSleep: 3, wantInErr: "listed more than once"},
		{name: "md5 not yet computed is accepted", docs: []string{filesDoc(
			[3]string{"a.webm", "100", ""},
			[3]string{"a.info.json", fmt.Sprint(len(info)), ""},
		)}},
		{name: "file never listed", docs: []string{filesDoc([3]string{"a.webm", "100", md5hex(video)})}, wantErr: true, wantSleep: 3, wantInErr: "a.info.json"},
		{name: "size mismatch", docs: []string{filesDoc(
			[3]string{"a.webm", "99", ""},
			[3]string{"a.info.json", fmt.Sprint(len(info)), ""},
		)}, wantErr: true, wantSleep: 3, wantInErr: "a.webm"},
		{name: "md5 mismatch", docs: []string{filesDoc(
			[3]string{"a.webm", "100", md5hex("other")},
			[3]string{"a.info.json", fmt.Sprint(len(info)), md5hex(info)},
		)}, wantErr: true, wantSleep: 3, wantInErr: "md5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeIA(t)
			fake.metadataHook = func(w http.ResponseWriter, _ string, call int) bool {
				fmt.Fprint(w, tt.docs[min(call, len(tt.docs))-1])
				return true
			}
			var sleeps []time.Duration
			c, _ := newTestClient(t, fake, WithVerifyPolling(5*time.Second, time.Hour), WithSleep(stopAfter(2, &sleeps)))
			err := c.Verify(context.Background(), item)
			if tt.wantErr {
				if !errors.Is(err, ErrNotVerified) || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("err = %v, want ErrNotVerified and DeadlineExceeded", err)
				}
				if !strings.Contains(err.Error(), tt.wantInErr) {
					t.Errorf("error %q does not mention %q", err, tt.wantInErr)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if len(sleeps) != tt.wantSleep {
				t.Errorf("sleeps = %v, want %d", sleeps, tt.wantSleep)
			}
			for _, d := range sleeps {
				if d != 5*time.Second {
					t.Errorf("poll interval = %v", d)
				}
			}
		})
	}
}

func TestVerifyEmptyFileRequiresKnownRemoteSize(t *testing.T) {
	tests := []struct {
		name    string
		size    string
		wantErr bool
	}{
		{"missing", "", true},
		{"null", `,"size":null`, true},
		{"empty string", `,"size":""`, true},
		{"numeric zero", `,"size":0`, false},
		{"string zero", `,"size":"0"`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := testItem(t, map[string]string{"empty.txt": ""}, "empty.txt")
			fake := newFakeIA(t)
			fake.setItem(item.Identifier, `{"files":[{"name":"empty.txt"`+tt.size+`}]}`)
			var sleeps []time.Duration
			c, _ := newTestClient(t, fake, WithSleep(stopAfter(0, &sleeps)))
			err := c.Verify(t.Context(), item)
			if tt.wantErr {
				if !errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), "size unavailable") {
					t.Fatalf("err = %v, want unknown-size verification failure", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestVerifyRequiresReadableRegularLocalFile(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{filepath.Join(dir, "deleted"), dir} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			item := domain.Item{Identifier: "id", Files: []domain.File{{Name: "a.webm", Path: path, Size: 5}}}
			fake := newFakeIA(t)
			fake.setItem("id", filesDoc([3]string{"a.webm", "5", md5hex("other")}))
			c, _ := newTestClient(t, fake)
			if err := c.Verify(t.Context(), item); err == nil {
				t.Fatal("verified without a readable regular local file")
			}
		})
	}
}

func TestFileMD5RejectsTruncatedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "short")
	if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path) // #nosec G304 -- path is in the test's temporary directory
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := fileMD5(t.Context(), f, 5); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short file error = %v, want unexpected EOF", err)
	}
}

func TestCancelledUploadAndVerifySkipLocalFileIO(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	item := domain.Item{
		Identifier: "id",
		Files:      []domain.File{{Name: "video.webm", Path: filepath.Join(t.TempDir(), "missing")}},
	}
	c, _ := newTestClient(t, newFakeIA(t))
	for name, operation := range map[string]func(context.Context, domain.Item) error{
		"upload": c.Upload,
		"append": c.Append,
		"verify": c.Verify,
	} {
		t.Run(name, func(t *testing.T) {
			if err := operation(ctx, item); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled operation returned %v", err)
			}
		})
	}
}

type cancellingReader struct {
	cancel context.CancelFunc
	calls  int
}

func (r *cancellingReader) Read(p []byte) (int, error) {
	r.calls++
	p[0] = 'x'
	r.cancel()
	return 1, nil
}

func TestChecksumReaderStopsBetweenReadsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	source := &cancellingReader{cancel: cancel}
	n, err := io.Copy(io.Discard, contextReader{ctx: ctx, reader: source})
	if !errors.Is(err, context.Canceled) || n != 1 || source.calls != 1 {
		t.Fatalf("read %d bytes in %d calls, error %v", n, source.calls, err)
	}
}

func TestVerifyErrors(t *testing.T) {
	t.Run("no identifier", func(t *testing.T) {
		c, _ := newTestClient(t, newFakeIA(t))
		if err := c.Verify(context.Background(), domain.Item{}); err == nil {
			t.Error("want error")
		}
	})
	t.Run("no files", func(t *testing.T) {
		fake := newFakeIA(t)
		c, _ := newTestClient(t, fake)
		if err := c.Verify(t.Context(), domain.Item{Identifier: "id"}); err == nil {
			t.Error("want error for an empty file set")
		}
		if calls := fake.metadataCallCount(); calls != 0 {
			t.Errorf("metadata calls = %d, want 0", calls)
		}
	})
	t.Run("duplicate file names", func(t *testing.T) {
		item := testItem(t, map[string]string{"a.mp4": "x"}, "a.mp4", "a.mp4")
		if err := os.WriteFile(item.Files[1].Path, []byte("y"), 0o600); err != nil {
			t.Fatal(err)
		}
		fake := newFakeIA(t)
		fake.setItem(item.Identifier, `{"files":[{"name":"a.mp4","size":1}]}`)
		c, _ := newTestClient(t, fake)
		if err := c.Verify(t.Context(), item); err == nil {
			t.Error("want duplicate file name error")
		}
		if calls := fake.metadataCallCount(); calls != 0 {
			t.Errorf("metadata calls = %d, want 0", calls)
		}
	})
	t.Run("metadata API error until the timeout", func(t *testing.T) {
		fake := newFakeIA(t)
		fake.metadataHook = func(w http.ResponseWriter, _ string, _ int) bool {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		var sleeps []time.Duration
		c, _ := newTestClient(t, fake, WithSleep(stopAfter(2, &sleeps)))
		item := testItem(t, map[string]string{"a": "x"}, "a")
		err := c.Verify(context.Background(), item)
		if !errors.Is(err, ErrNotVerified) || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "403") {
			t.Errorf("err = %v, want ErrNotVerified with the timeout and the last answer", err)
		}
		if len(sleeps) != 3 {
			t.Errorf("slept %d times, want 3", len(sleeps))
		}
	})
	t.Run("timeout during request", func(t *testing.T) {
		fake := newFakeIA(t)
		c, _ := newTestClient(t, fake, WithVerifyPolling(time.Hour, time.Nanosecond))
		item := testItem(t, map[string]string{"a": "x"}, "a")
		err := c.Verify(context.Background(), item)
		if !errors.Is(err, ErrNotVerified) || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v", err)
		}
	})
}

// TestVerifyPollsThroughBadAnswers checks that one bad answer after a complete
// upload does not fail it.
func TestVerifyPollsThroughBadAnswers(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	complete := filesDoc([3]string{"a.webm", "5", md5hex("video")})
	for name, bad := range map[string]func(http.ResponseWriter){
		"forbidden":               status(http.StatusForbidden),
		"maintenance page":        func(w http.ResponseWriter) { fmt.Fprint(w, "<html>back soon</html>") },
		"error document":          func(w http.ResponseWriter) { fmt.Fprint(w, `{"error":"unavailable"}`) },
		"document without files":  func(w http.ResponseWriter) { fmt.Fprint(w, `{"created":1}`) },
		"outage beyond one retry": status(http.StatusServiceUnavailable),
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeIA(t)
			fake.metadataHook = func(w http.ResponseWriter, _ string, call int) bool {
				if call <= 5 { // one more than the retries of a single request
					bad(w)
					return true
				}
				fmt.Fprint(w, complete)
				return true
			}
			c, _ := newTestClient(t, fake)
			if err := c.Verify(t.Context(), item); err != nil {
				t.Fatalf("complete upload not verified: %v", err)
			}
		})
	}
}

// TestVerifyStopsOnPermanentFailures checks that a worker is not held until
// the timeout by a failure that asking again cannot change.
func TestVerifyStopsOnPermanentFailures(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	for name, answer := range map[string]func(http.ResponseWriter){
		"oversized answer": func(w http.ResponseWriter) { fmt.Fprint(w, strings.Repeat(" ", 2048)) },
		"insecure redirect": func(w http.ResponseWriter) {
			w.Header().Set("Location", "http://archive.example/")
			w.WriteHeader(http.StatusFound)
		},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeIA(t)
			fake.metadataHook = func(w http.ResponseWriter, _ string, _ int) bool {
				answer(w)
				return true
			}
			var sleeps []time.Duration
			c, _ := newTestClient(t, fake, WithSleep(stopAfter(2, &sleeps)))
			c.maxJSON = 1024
			if err := c.Verify(t.Context(), item); err == nil || errors.Is(err, ErrNotVerified) {
				t.Errorf("err = %v, want the permanent failure", err)
			}
			if len(sleeps) != 0 {
				t.Errorf("polled again after %v", sleeps)
			}
		})
	}
}

func TestPresentAsksOnceAndNeverGuesses(t *testing.T) {
	const content = "segment"
	sum := md5hex(content)
	size := fmt.Sprint(len(content))
	item := testItem(t, map[string]string{"a.mkv": content, "b.mkv": content}, "a.mkv", "b.mkv")
	a := [3]string{"a.mkv", size, sum}
	for _, test := range []struct {
		name    string
		doc     string
		want    bool
		wantErr error
	}{
		{name: "both files", doc: filesDoc(a, [3]string{"b.mkv", size, sum}), want: true},
		{name: "no item", doc: `{}`},
		{name: "one file missing", doc: filesDoc(a)},
		{name: "other size", doc: filesDoc(a, [3]string{"b.mkv", "99", ""}), wantErr: domain.ErrRemoteFileDiffers},
		{name: "other checksum", doc: filesDoc(a, [3]string{"b.mkv", size, md5hex("other")}), wantErr: domain.ErrRemoteFileDiffers},
		{name: "a missing file does not hide a conflict", doc: filesDoc([3]string{"b.mkv", "99", ""}), wantErr: domain.ErrRemoteFileDiffers},
		{name: "checksum not computed yet", doc: filesDoc(a, [3]string{"b.mkv", size, ""}), wantErr: ErrNotVerified},
		{name: "conflicting duplicate entry", doc: filesDoc(a, a, [3]string{"a.mkv", "99", ""}), wantErr: domain.ErrRemoteFileDiffers},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			c, rec := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests++
				_, _ = io.WriteString(w, test.doc)
			}))
			got, err := c.Present(t.Context(), item)
			if got != test.want || !errors.Is(err, test.wantErr) {
				t.Fatalf("Present = %t, %v; want %t, %v", got, err, test.want, test.wantErr)
			}
			if requests != 1 || len(rec.all()) != 0 {
				t.Errorf("made %d requests and slept %v; want one request and no waiting", requests, rec.all())
			}
		})
	}
}

func TestPresentReportsFailuresInsteadOfAbsence(t *testing.T) {
	item := testItem(t, map[string]string{"a.mkv": "x"}, "a.mkv")
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"error":"unavailable"}`)
	}))
	if present, err := c.Present(t.Context(), item); err == nil || present {
		t.Errorf("server error: Present = %t, %v; want an error", present, err)
	}
	if present, err := c.Present(t.Context(), domain.Item{Identifier: "x"}); err == nil || present {
		t.Errorf("no files: Present = %t, %v; want an error", present, err)
	}
}
