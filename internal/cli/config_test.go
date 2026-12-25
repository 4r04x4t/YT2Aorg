package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// TestServeResolvesCookiesPath checks that the server gets the same absolute
// cookies path as `archive`: downloads run in other directories, where a
// relative path names no file. It refuses to start with a file that is not
// there, because every job would fail; with the web interface it starts, and the
// setup page explains what is missing.
func TestServeResolvesCookiesPath(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	// The working directory may differ from dir by a symlink (macOS).
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("cookies.txt", []byte("# Netscape HTTP Cookie File\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, cookies, want, refusal string
	}{
		{"not set", "", "", ""},
		{"relative", "cookies.txt", filepath.Join(wd, "cookies.txt"), ""},
		{"absolute", filepath.Join(wd, "cookies.txt"), filepath.Join(wd, "cookies.txt"), ""},
		{"missing", "typo.txt", "", filepath.Join(wd, "typo.txt")},
		{"directory", ".", "", "not a regular file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got config.Config
			started := false
			deps := Deps{
				ServerStatus: func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
					return ServerStatus{Ready: tt.refusal == "", WebEnabled: tt.refusal != ""}, nil
				},
				Serve: func(_ context.Context, cfg config.Config, _ config.Paths) error {
					got, started = cfg, true
					return nil
				},
			}
			code, _, errOut := runWith(t, deps, "serve", "--config", writeCookiesConfig(t, tt.cookies))
			if tt.refusal != "" {
				if code != ExitOK || !started || !filepath.IsAbs(got.Cookies) {
					t.Errorf("with the web interface: code = %d, started = %t, cookies = %q, stderr = %q", code, started, got.Cookies, errOut)
				}
				started = false
				code, _, errOut = runWith(t, deps, "serve", "--config", writeCookiesConfig(t, tt.cookies, "web.enabled: false"))
				if code != ExitError || started || !strings.Contains(errOut, tt.refusal) {
					t.Errorf("code = %d, started = %t, stderr = %q; want a refusal with %q", code, started, errOut, tt.refusal)
				}
				return
			}
			if code != ExitOK || errOut != "" || got.Cookies != tt.want {
				t.Errorf("code = %d, cookies = %q, stderr = %q; want cookies %q", code, got.Cookies, errOut, tt.want)
			}
		})
	}
}

// TestJobsWorkWithoutCookiesFile: looking after the queue needs no session, so
// a missing file must not get in the way.
func TestJobsWorkWithoutCookiesFile(t *testing.T) {
	code, _, errOut := runWith(t, Deps{
		NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
			return &fakeJobService{}, nil
		},
	}, "jobs", "--config", writeCookiesConfig(t, "typo.txt"), "list")
	if code != ExitOK || errOut != "" {
		t.Errorf("code = %d, stderr = %q", code, errOut)
	}
}

func writeCookiesConfig(t *testing.T, cookies string, more ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("cookies: '"+cookies+"'\n"+strings.Join(more, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
