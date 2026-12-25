package iarchive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// TestNewKeysDuringRequests replaces the keys while requests are running. No
// request may mix an old and a new key, and no error may show either of them.
func TestNewKeysDuringRequests(t *testing.T) {
	t.Parallel()

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		access, secret, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Authorization"), "LOW "), ":")
		if strings.TrimPrefix(access, "ACCESS-") != strings.TrimPrefix(secret, "SECRET-") {
			t.Errorf("a request mixes two pairs of keys")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"error": "the key `+access+` with secret `+secret+` is wrong"}`) // #nosec G705 -- a fake server
	}))
	defer server.Close()
	pair := func(name string) Credentials {
		return Credentials{AccessKey: "ACCESS-" + name, SecretKey: "SECRET-" + name}
	}
	client, err := New(pair("0"), WithS3URL(server.URL), WithArchiveURL(server.URL), WithHTTPClient(server.Client()))
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range 20 {
		group.Go(func() {
			for range 5 {
				err := client.CheckKeys(t.Context())
				if !errors.Is(err, domain.ErrArchiveKeys) || strings.Contains(err.Error(), "ACCESS-") || strings.Contains(err.Error(), "SECRET-") {
					t.Errorf("err = %v", err)
				}
			}
		})
	}
	for _, name := range []string{"1", "2", "3", "4", "5"} {
		client.UseCredentials(pair(name))
	}
	group.Wait()
	if text := client.redact("ACCESS-0 SECRET-3 ACCESS-5"); strings.Contains(text, "-") {
		t.Errorf("redacted = %q", text)
	}
	client.UseCredentials(Credentials{})
	if err := client.CheckKeys(t.Context()); !errors.Is(err, ErrNoCredentials) {
		t.Errorf("without keys: %v", err)
	}
	for range 2 * maxOldKeys {
		client.UseCredentials(pair("x"))
	}
	if len(client.keys.old) != maxOldKeys {
		t.Errorf("%d old pairs are kept", len(client.keys.old))
	}
}

func TestUploadReportsProgress(t *testing.T) {
	t.Parallel()

	const size = 1 << 20
	failed := false
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if !failed {
			failed = true
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := New(Credentials{AccessKey: "a", SecretKey: "s"}, WithS3URL(server.URL), WithArchiveURL(server.URL),
		WithHTTPClient(server.Client()), WithRetry(RetryPolicy{MaxAttempts: 2}))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var reports []ports.TransferProgress
	ctx := ports.WithProgress(t.Context(), func(p ports.TransferProgress) {
		mu.Lock()
		defer mu.Unlock()
		reports = append(reports, p)
	})
	if err := client.Upload(ctx, domain.Item{Identifier: "item", Files: []domain.File{{Path: path, Name: "video.mp4", Size: size}}}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	starts := 0
	for at, report := range reports {
		if report.Step != ports.StepUpload || report.File != "video.mp4" || report.Total != size || report.Done > size {
			t.Fatalf("report %d = %+v", at, report)
		}
		if report.Done == 0 {
			starts++
		}
	}
	if starts != 2 || reports[len(reports)-1].Done != size || len(reports) > 20 {
		t.Errorf("%d attempts in %d reports, the last is %+v", starts, len(reports), reports[len(reports)-1])
	}
	// Nobody has to listen.
	if err := client.Upload(context.Background(), domain.Item{Identifier: "item", Files: []domain.File{{Path: path, Name: "video.mp4", Size: size}}}); err != nil {
		t.Error(err)
	}
}
