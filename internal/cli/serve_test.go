package cli

import (
	"bytes"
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

func TestServeSaysFirstThatTelegramIsOff(t *testing.T) {
	t.Parallel()

	for lang, want := range map[string][]string{
		"en": {"Telegram bot: off (the token is missing", "yt2aorg jobs add <link>", "Live stream workers: 2",
			"on Linux, macOS and FreeBSD the file needs mode 0600"},
		"hu": {"Telegram-bot: kikapcsolva (a token hiányzik", "yt2aorg jobs add <hivatkozás>", "Élő közvetítések folyamatai: 2",
			"Linuxon, macOS-en és FreeBSD-n a fájlhoz 0600-as"},
	} {
		dir := t.TempDir()
		configPath := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(configPath, []byte("threads:\n  live: 2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		deps := Deps{
			Lang: lang,
			ServerStatus: func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
				return ServerStatus{Ready: true, BotReason: "missing_token", Checks: []CheckItem{{Name: "yt-dlp", OK: true}}}, nil
			},
			Serve: func(context.Context, config.Config, config.Paths) error { return nil },
		}
		code, out, _ := runWith(t, deps, "serve", "--config", configPath)
		if code != ExitOK {
			t.Fatalf("%s: code=%d", lang, code)
		}
		for _, line := range want {
			if !strings.Contains(out, line) {
				t.Errorf("%s: output lacks %q:\n%s", lang, line, out)
			}
		}
		first := strings.Join(strings.Split(out, "\n")[:4], "\n")
		if !strings.Contains(first, want[0]) || !strings.Contains(first, want[1]) {
			t.Errorf("%s: first lines do not mention Telegram and the alternative:\n%s", lang, first)
		}
	}
}

func TestServeReportsCancellationThatNobodyAskedFor(t *testing.T) {
	t.Parallel()

	deps := Deps{
		Lang: "en",
		ServerStatus: func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
			return ServerStatus{Ready: true}, nil
		},
		Serve: func(context.Context, config.Config, config.Paths) error {
			return errors.Join(errors.New("queue is damaged"), context.Canceled)
		},
	}
	code, _, errOut := runWith(t, deps, "serve")
	if code != ExitError || !strings.Contains(errOut, "queue is damaged") {
		t.Fatalf("code=%d stderr=%q, want the fatal error", code, errOut)
	}
}

// A server that cannot close its database reports that, also when it was told to
// stop.
func TestServeShowsAnErrorOfTheShutdown(t *testing.T) {
	t.Parallel()

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := Execute(ctx, []string{"serve"}, &stdout, &stderr, testInfo, Deps{
		Lang:  "en",
		Paths: func() (config.Paths, error) { return config.Paths{Config: dir, Data: dir, Work: dir, Bin: dir}, nil },
		ServerStatus: func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
			return ServerStatus{Ready: true}, nil
		},
		Serve: func(context.Context, config.Config, config.Paths) error {
			stop()
			return errors.New("close job database: disk full")
		},
	})
	if code != ExitError || stderr.String() != "Error: close job database: disk full\nStopped.\n" {
		t.Errorf("code = %d, stderr = %q", code, stderr.String())
	}
}
