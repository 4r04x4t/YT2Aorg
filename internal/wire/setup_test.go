package wire

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/secretbox"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/tools"
	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// fakeReleases serves a yt-dlp asset with SHA2-256SUMS and, when withDeno is
// set, a Deno zip with its .sha256sum.
func fakeReleases(t *testing.T, goos, goarch string, withDeno bool) *httptest.Server {
	t.Helper()
	ytAsset, err := tools.YtDlpAsset(goos, goarch, false)
	if err != nil {
		t.Skip(err)
	}
	ytBody := []byte("#!/bin/sh\necho 2026.12.06\n")
	files := map[string][]byte{"/yt/" + ytAsset: ytBody, "/yt/SHA2-256SUMS": []byte(sum(ytBody) + "  " + ytAsset + "\n")}
	if withDeno {
		denoAsset, err := tools.DenoAsset(goos, goarch, false)
		if err != nil {
			t.Skip(err)
		}
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		name := "deno"
		if goos == "windows" {
			name = "deno.exe"
		}
		f, _ := zw.Create(name)
		_, _ = f.Write([]byte("#!/bin/sh\necho deno 2.9.8\n"))
		_ = zw.Close()
		files["/deno/"+denoAsset] = buf.Bytes()
		files["/deno/"+denoAsset+".sha256sum"] = []byte(sum(buf.Bytes()) + "  " + denoAsset + "\n")
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestEnsureSecretKeyCreatesPrivateStableKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	w := &wiring{}
	paths := config.Paths{Config: path}
	if err := w.EnsureSecretKey(context.Background(), paths); err != nil {
		t.Fatal(err)
	}
	keyPath := paths.SecretKeyFile()
	first, err := secretbox.LoadKey(nil, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(keyPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("key file mode = %o, want 600", info.Mode().Perm())
		}
	}
	if err := w.EnsureSecretKey(context.Background(), paths); err != nil {
		t.Fatal(err)
	}
	second, err := secretbox.LoadKey(nil, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("ensuring the key replaced existing key material")
	}
}

func TestEnsureSecretKeyRejectsInvalidEnvironmentKey(t *testing.T) {
	w := &wiring{sys: System{Getenv: func(string) string { return "invalid" }}}
	err := w.EnsureSecretKey(context.Background(), config.Paths{Config: t.TempDir()})
	if err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("EnsureSecretKey error = %v, want invalid key error", err)
	}
}

func TestInstallTools(t *testing.T) {
	for _, withDeno := range []bool{true, false} {
		sys, _ := testSystem(t)
		srv := fakeReleases(t, sys.GOOS, sys.GOARCH, withDeno)
		sys.ToolOptions = []tools.Option{
			tools.WithHTTPClient(srv.Client()),
			tools.WithYtDlpBaseURL(srv.URL + "/yt"),
			tools.WithDenoBaseURL(srv.URL + "/deno"),
		}
		w := &wiring{sys: sys}
		paths, _ := w.paths()
		var log []string
		err := w.InstallTools(context.Background(), paths, func(s string) { log = append(log, s) })
		if err != nil {
			t.Fatalf("withDeno=%v: %v (%v)", withDeno, err, log)
		}
		joined := strings.Join(log, "\n")
		if !strings.Contains(joined, "yt-dlp installed") {
			t.Errorf("log = %s", joined)
		}
		if withDeno != strings.Contains(joined, "Deno installed") {
			t.Errorf("withDeno=%v log = %s", withDeno, joined)
		}
	}
}

func TestInstallToolsYtDlpFailure(t *testing.T) {
	sys, _ := testSystem(t)
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	sys.ToolOptions = []tools.Option{tools.WithHTTPClient(srv.Client()), tools.WithYtDlpBaseURL(srv.URL)}
	w := &wiring{sys: sys}
	paths, _ := w.paths()
	if err := w.InstallTools(context.Background(), paths, func(string) {}); err == nil {
		t.Fatal("want error when yt-dlp cannot be downloaded")
	}
}

func TestTrimVersion(t *testing.T) {
	long := strings.Repeat("x", 80)
	if got := trimVersion(long); len([]rune(got)) != 61 {
		t.Errorf("trimVersion len = %d", len([]rune(got)))
	}
	if trimVersion(" v1 ") != "v1" {
		t.Error("trim")
	}
}
