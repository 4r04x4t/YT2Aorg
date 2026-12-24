package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// options points the package-level functions at a fake release server.
func (f *fakeRelease) options() []Option {
	return []Option{
		WithHTTPClient(f.srv.Client()),
		WithYtDlpBaseURL(f.srv.URL + "/yt"),
		WithDenoBaseURL(f.srv.URL + "/deno"),
		WithMusl(false),
	}
}

func TestPackageLevelInstallAndDetect(t *testing.T) {
	f := newFakeRelease(t)
	ytdlp := []byte("linux binary")
	f.serve("/yt/SHA2-256SUMS", ytdlpSums(map[string][]byte{"yt-dlp_linux": ytdlp}))
	f.serve("/yt/yt-dlp_linux", ytdlp)
	deno := []byte("deno binary")
	serveDeno(f, "deno-x86_64-unknown-linux-gnu.zip", makeZip(t, zipEntry{name: "deno", body: deno}))
	dataDir := t.TempDir()

	got, err := InstallYtDlp(context.Background(), dataDir, "linux", "amd64", f.options()...)
	if err != nil {
		t.Fatalf("InstallYtDlp() error = %v", err)
	}
	if want := filepath.Join(dataDir, "bin", "yt-dlp"); got != want {
		t.Fatalf("InstallYtDlp() = %q, want %q", got, want)
	}
	assertExecutable(t, got, ytdlp)

	got, err = InstallDeno(context.Background(), dataDir, "linux", "amd64", f.options()...)
	if err != nil {
		t.Fatalf("InstallDeno() error = %v", err)
	}
	if want := filepath.Join(dataDir, "bin", "deno"); got != want {
		t.Fatalf("InstallDeno() = %q, want %q", got, want)
	}
	assertExecutable(t, got, deno)
}

func TestPackageLevelDetect(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperEnv, "version")
	got, err := Detect(context.Background(), t.TempDir(), Deno,
		WithLookPath(func(string) (string, error) { return self, nil }),
		withToolHelperEnvironment(),
	)
	if err != nil {
		t.Fatalf("Detect() error = %v", err)
	}
	if got.Version != "2.9.8" || got.Path != self || got.Managed {
		t.Fatalf("Detect() = %+v, want version 2.9.8 from %s", got, self)
	}
}
