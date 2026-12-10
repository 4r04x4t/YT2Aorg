package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/config"
)

func TestServeLoadsConfigAndStartsServer(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	configPath := filepath.Join(dir, "custom.yaml")
	if err := os.WriteFile(configPath, []byte("server:\n  max_attempts: 9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var got config.Config
	called := false
	deps := Deps{
		Lang: "en",
		ServerStatus: func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
			return ServerStatus{Ready: true, BotEnabled: true, BotUsers: 2, Workers: 1}, nil
		},
		Serve: func(_ context.Context, cfg config.Config, _ config.Paths) error {
			called = true
			got = cfg
			return nil
		},
	}
	code, out, errOut := runWith(t, deps, "serve", "--config", configPath)
	if code != ExitOK || errOut != "" || !called {
		t.Fatalf("code=%d called=%t stdout=%q stderr=%q", code, called, out, errOut)
	}
	if got.Server.MaxAttempts != 9 || !strings.Contains(out, "server") {
		t.Fatalf("cfg=%+v stdout=%q", got.Server, out)
	}
}

func TestServeSurfacesMissingAndFailedDependency(t *testing.T) {
	t.Parallel()

	code, _, errOut := runWith(t, Deps{Lang: "en"}, "serve")
	if code != ExitError || !strings.Contains(errOut, errNotWired.Error()) {
		t.Fatalf("unwired: code=%d stderr=%q", code, errOut)
	}
	serveErr := errors.New("queue unavailable")
	code, _, errOut = runWith(t, Deps{
		Lang: "en",
		ServerStatus: func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
			return ServerStatus{Ready: true}, nil
		},
		Serve: func(context.Context, config.Config, config.Paths) error { return serveErr },
	}, "serve")
	if code != ExitError || !strings.Contains(errOut, serveErr.Error()) {
		t.Fatalf("failed: code=%d stderr=%q", code, errOut)
	}
}

func TestServeRefusesUnreadyRuntimeAndReportsIt(t *testing.T) {
	t.Parallel()

	called := false
	deps := Deps{
		Lang: "en",
		ServerStatus: func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
			return ServerStatus{
				Ready:  false,
				Checks: []CheckItem{{Name: "yt-dlp", Detail: "not found", Hint: "run setup"}},
			}, nil
		},
		Serve: func(context.Context, config.Config, config.Paths) error {
			called = true
			return nil
		},
	}
	code, out, errOut := runWith(t, deps, "serve")
	if code != ExitError || called || !strings.Contains(out, "yt-dlp") ||
		!strings.Contains(errOut, "setup") {
		t.Fatalf("code=%d called=%t out=%q stderr=%q", code, called, out, errOut)
	}
}
