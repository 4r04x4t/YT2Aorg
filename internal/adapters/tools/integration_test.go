//go:build integration

package tools

import (
	"context"
	"runtime"
	"testing"
	"time"
)

// TestIntegrationInstallFromGitHub downloads the real latest releases.
// Run with: go test -tags integration -run Integration ./internal/adapters/tools/
func TestIntegrationInstallFromGitHub(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	m := New(t.TempDir())

	installs := map[string]func(context.Context, string, string) (string, error){
		YtDlp: m.InstallYtDlp,
		Deno:  m.InstallDeno,
	}
	for name, install := range installs {
		path, err := install(ctx, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			t.Fatalf("install %s: %v", name, err)
		}
		tool, err := m.Detect(ctx, name)
		if err != nil {
			t.Fatalf("Detect(%s): %v", name, err)
		}
		if tool.Path != path || !tool.Managed || tool.Version == "" {
			t.Fatalf("Detect(%s) = %+v, want managed copy at %s", name, tool, path)
		}
		t.Logf("%s %s at %s", name, tool.Version, tool.Path)
	}
}
