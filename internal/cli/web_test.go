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

func runWebLoginWith(t *testing.T, lang string, link WebLink, err error) (code int, out, errOut string) {
	t.Helper()
	return runWith(t, Deps{
		Lang: lang,
		Paths: func() (config.Paths, error) {
			return config.Paths{Config: t.TempDir()}, nil
		},
		WebLogin: func(context.Context, config.Config, config.Paths) (WebLink, error) { return link, err },
	}, "web", "login")
}

func TestWebLoginPrintsTheLink(t *testing.T) {
	t.Parallel()

	link := WebLink{URL: "http://127.0.0.1:8091/login#t=TOKEN", Minutes: 10, Tunnel: "ssh -L 8091:127.0.0.1:8091 root@203.0.113.10"}
	code, out, errOut := runWebLoginWith(t, "en", link, nil)
	want := `Open this link in your browser. It works once, within 10 minutes:

  http://127.0.0.1:8091/login#t=TOKEN

Is your browser on another computer? Then open a second terminal window on that computer, run this command in it, log in to the server as usual, and leave the window open:

  ssh -L 8091:127.0.0.1:8091 root@203.0.113.10

If you are already connected with this command, just open the link.
`
	if code != ExitOK || errOut != "" || out != want {
		t.Errorf("code %d, stderr %q\n%s", code, errOut, out)
	}
	link.TunnelHost = true
	if _, out, _ := runWebLoginWith(t, "hu", link, nil); !strings.Contains(out, "A SERVER helyére") || !strings.Contains(out, "Nyissa meg") {
		t.Errorf("Hungarian:\n%s", out)
	}
	link.Tunnel = ""
	if _, out, _ := runWebLoginWith(t, "en", link, nil); strings.Contains(out, "SERVER") || strings.Contains(out, "another computer") {
		t.Errorf("a public address needs no tunnel:\n%s", out)
	}
}

func TestWebLoginExplainsProblems(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		problem WebLoginProblem
		want    []string
	}{
		"off":         {WebLoginProblem{Reason: WebLoginOff}, []string{"The web interface is off: web.enabled is false"}},
		"not running": {WebLoginProblem{Reason: WebLoginNotRunning, Path: "/data", Command: "yt2aorg serve"}, []string{"/data", "Start it with:\n\n  yt2aorg serve\n"}},
		"service": {WebLoginProblem{Reason: WebLoginNotRunning, Path: "/data", Command: "yt2aorg serve", Service: "sudo yt2aorg web login"},
			// The first command is the one that people copy.
			[]string{"installed as a service. Its login link comes from this command:\n\n  sudo yt2aorg web login\n\nOnly if you want a second server", "/data", "\n  yt2aorg serve\n"}},
		"other user": {WebLoginProblem{Reason: WebLoginOtherUser, Path: "/data", Command: "sudo x"}, []string{"The folder /data belongs", "\n  sudo x\n"}},
	} {
		code, out, errOut := runWebLoginWith(t, "en", WebLink{}, &test.problem)
		if code != ExitError || out != "" {
			t.Errorf("%s: code %d, stdout %q", name, code, out)
		}
		for _, want := range test.want {
			if !strings.Contains(errOut, want) {
				t.Errorf("%s: %q is missing:\n%s", name, want, errOut)
			}
		}
	}
	if code, _, errOut := runWebLoginWith(t, "en", WebLink{}, errors.New("disk full")); code != ExitError || !strings.Contains(errOut, "disk full") {
		t.Errorf("another error: %d %q", code, errOut)
	}
	if text := (&WebLoginProblem{Reason: "r", Path: "p"}).Error(); !strings.Contains(text, "r: p") {
		t.Errorf("text = %q", text)
	}
	if code, _, errOut := runWith(t, Deps{Lang: "en"}, "web", "login"); code != ExitError || !strings.Contains(errOut, errNotWired.Error()) {
		t.Errorf("not wired: %d %q", code, errOut)
	}
}

// serveWith runs `serve` on a server with this status.
func serveWith(t *testing.T, lang string, status ServerStatus) (code int, called bool, out, errOut string) {
	t.Helper()
	code, out, errOut = runWith(t, Deps{
		Lang:         lang,
		ServerStatus: func(context.Context, config.Config, config.Paths) (ServerStatus, error) { return status, nil },
		Serve:        func(context.Context, config.Config, config.Paths) error { called = true; return nil },
	}, "serve")
	return code, called, out, errOut
}

func setupStatus() ServerStatus {
	return ServerStatus{
		BotReason: "no_users", WebEnabled: true, WebURL: "http://127.0.0.1:8091", WebLogin: "yt2aorg web login",
		WebTunnel: "ssh -L x SERVER", WebTunnelHost: true, Checks: []CheckItem{{Name: "yt-dlp", Detail: "not found"}},
	}
}

func TestServeTellsWhereTheWebInterfaceIs(t *testing.T) {
	t.Parallel()

	code, called, out, _ := serveWith(t, "en", setupStatus())
	if code != ExitOK || !called {
		t.Fatalf("setup mode does not start: %d %v", code, called)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if !strings.Contains(strings.Join(lines[:4], "\n"), "Telegram bot: off") || !strings.Contains(lines[len(lines)-1], "the queue is paused") {
		t.Errorf("order of the lines:\n%s", out)
	}
	for _, want := range []string{"Web interface: http://127.0.0.1:8091", "yt2aorg web login", "ssh -L x SERVER", "SERVER stands for"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is missing:\n%s", want, out)
		}
	}
}

// A command in the middle of a sentence is hard to copy for somebody who does
// not know where it begins.
func TestCommandsStandOnLinesOfTheirOwn(t *testing.T) {
	t.Parallel()

	for _, lang := range []string{"en", "hu"} {
		_, _, out, _ := serveWith(t, lang, setupStatus())
		for _, want := range []string{"\n  ssh -L x SERVER\n", "\n  yt2aorg web login\n"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: %q is missing:\n%s", lang, want, out)
			}
		}
	}
}

func TestServeWithAPublicAddress(t *testing.T) {
	t.Parallel()

	status := setupStatus()
	status.Ready, status.WebTunnel, status.WebTunnelHost, status.WebURL = true, "", false, "https://archive.example.org"
	_, _, out, _ := serveWith(t, "hu", status)
	if !strings.Contains(out, "Webes felület: https://archive.example.org") {
		t.Errorf("the address is missing:\n%s", out)
	}
	for _, wrong := range []string{"ssh", "szünetel", "SERVER"} {
		if strings.Contains(out, wrong) {
			t.Errorf("%q is wrong here:\n%s", wrong, out)
		}
	}
}

func TestServeWithoutAWebInterface(t *testing.T) {
	t.Parallel()

	for _, reason := range []string{"disabled", "address_in_use", "already_running", "address_unusable", "state_dir", "tls_files"} {
		for _, lang := range []string{"en", "hu"} {
			_, called, out, _ := serveWith(t, lang, ServerStatus{Ready: true, BotReason: "no_users", WebReason: reason, WebDir: "/data/web"})
			if !called || strings.Contains(out, "web_reason") || strings.Contains(out, "{") {
				t.Errorf("%s, %s: called=%v\n%s", reason, lang, called, out)
			}
		}
	}
	code, called, _, errOut := serveWith(t, "en", ServerStatus{BotReason: "no_users", WebReason: "address_in_use"})
	if code != ExitError || called || errOut == "" {
		t.Errorf("neither ready nor a web interface: code %d, called %v", code, called)
	}
}

func TestConfigFileOfTheFlagIsKnown(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "other.yaml")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var got config.Paths
	runWith(t, Deps{Lang: "en", WebLogin: func(_ context.Context, _ config.Config, paths config.Paths) (WebLink, error) {
		got = paths
		return WebLink{}, nil
	}}, "web", "login", "--config", file)
	if got.ConfigFile() != file {
		t.Errorf("configuration file = %q, want %q", got.ConfigFile(), file)
	}
}
