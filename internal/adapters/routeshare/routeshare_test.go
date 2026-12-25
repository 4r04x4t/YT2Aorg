package routeshare

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routefront"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routewg"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routewg/wgtest"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const site = "media.test"

// program returns the route as one program has it. Locks belong to open files, so two of
// them in one process keep each other out as two processes do.
func program(t *testing.T, folder, file string) *Route {
	t.Helper()
	tunnel, err := routewg.New(routewg.Options{Name: "home", File: file, Greet: time.Second, Patience: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	front := &routefront.Front{}
	r := New(Options{Name: "home", Folder: folder, Route: tunnel, Front: front})
	t.Cleanup(func() { _, _ = r.Close(), front.Close() })
	return r
}

func newPeer(t *testing.T) *wgtest.Peer {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hello") }))
	t.Cleanup(server.Close)
	return (&wgtest.Peer{Sites: map[string]string{site + ":80": server.Listener.Addr().String()}}).Start(t)
}

func checkSite(t *testing.T, r *Route) {
	t.Helper()
	client := http.Client{Transport: r.Plain(), Timeout: 20 * time.Second}
	response, err := client.Get("http://" + site + "/") //nolint:noctx // a test
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if text, err := io.ReadAll(response.Body); err != nil || string(text) != "hello" {
		t.Errorf("%q, %v", text, err)
	}
}

func problem(err error) domain.RouteProblem {
	if !errors.Is(err, domain.ErrRouteDown) {
		return ""
	}
	return problemOf(err)
}

// TestAnOfferedTunnel: a program that could not open the tunnel itself uses the one of the
// server, also when the server has not needed it yet.
func TestAnOfferedTunnel(t *testing.T) {
	peer, folder := newPeer(t), filepath.Join(t.TempDir(), "routes")
	server, command := program(t, folder, peer.File("x")), program(t, folder, peer.File("x"))
	if err := server.Offer(); err != nil {
		t.Fatal(err)
	}
	if state, _ := server.State(); state != domain.RouteUnused || peer.Received() != 0 {
		t.Errorf("the tunnel was opened: %s", state)
	}
	checkSite(t, command)
	if command.guest == nil {
		t.Error("the command has a tunnel of its own")
	}
	if err := command.Offer(); err != nil || command.lock != nil {
		t.Errorf("a second offer: %v", err)
	}
}

func TestTwoProgramsUseOneTunnel(t *testing.T) {
	peer, folder := newPeer(t), filepath.Join(t.TempDir(), "routes")
	first, second := program(t, folder, peer.File("x")), program(t, folder, peer.File("x"))
	if state, _ := second.State(); state != domain.RouteUnused {
		t.Errorf("state = %s", state)
	}
	checkSite(t, first)
	checkSite(t, second)
	if first.guest != nil || second.guest == nil {
		t.Error("the second program has a tunnel of its own")
	}
	for name, r := range map[string]*Route{"owner": first, "guest": second} {
		if state, why := r.State(); state != domain.RouteUp || why != "" {
			t.Errorf("%s: %s, %s", name, state, why)
		}
	}
	if _, err := second.Dial(t.Context(), "unknown.test:80"); err == nil || errors.Is(err, domain.ErrRouteDown) {
		t.Errorf("a name that does not exist: %v", err)
	}
	checkModes(t, folder)

	// The owner ends, and the other one goes on alone.
	if err := first.Close(); err != nil {
		t.Error(err)
	}
	if err := first.Ready(t.Context()); problem(err) == "" {
		t.Errorf("a closed route: %v", err)
	}
	if err := second.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkSite(t, second)
	if second.lock == nil {
		t.Error("nobody owns the tunnel")
	}
	names := peer.Asked()
	slices.Sort(names)
	if names = slices.Compact(names); !slices.Equal(names, []string{site, "unknown.test"}) {
		t.Errorf("names in the tunnel: %v", names)
	}
}

// checkModes: nobody else may use the tunnel.
func checkModes(t *testing.T, folder string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{folder: 0o700, filepath.Join(folder, "home.proxy"): 0o600, filepath.Join(folder, "home.lock"): 0o600} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
				t.Errorf("%s: %v, %v", path, info.Mode(), err)
			}
		}
	}
}

// TestAGuestLearnsWhatIsWrong: the reason comes from the owner of the tunnel.
func TestAGuestLearnsWhatIsWrong(t *testing.T) {
	peer, folder := newPeer(t), t.TempDir()
	first, second := program(t, folder, peer.File("x")), program(t, folder, peer.File("x"))
	checkSite(t, first)
	conn, err := second.Dial(t.Context(), site+":80")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	peer.Stop()
	_, _ = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: media.test\r\n\r\n")
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.ReadAll(conn); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("a connection of the guest hangs after the end of the tunnel")
	}
	for name, err := range map[string]error{"ready": second.Ready(t.Context()), "a connection": second1(second.Dial(t.Context(), site+":80"))} {
		if problem(err) != domain.RouteNoHandshake {
			t.Errorf("%s: %v", name, err)
		}
	}
	if state, why := second.State(); state != domain.RouteDown || why != domain.RouteNoHandshake {
		t.Errorf("state = %s, %s", state, why)
	}
}

func second1(_ net.Conn, err error) error { return err }

// TestAnotherProgramThatDoesNotShare: without the note of the owner nothing goes another
// way, and no second tunnel is opened.
func TestAnotherProgramThatDoesNotShare(t *testing.T) {
	peer, folder := newPeer(t), t.TempDir()
	first, second := program(t, folder, peer.File("x")), program(t, folder, peer.File("x"))
	if err := first.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	const login = "a:MARKER"
	for name, note := range map[string]string{
		"empty": "", "another computer": "http://" + login + "@192.0.2.1:1\n", "nobody there": "http://" + login + "@127.0.0.1:1\n",
	} {
		if err := os.WriteFile(filepath.Join(folder, "home.proxy"), []byte(note), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		err := second.Ready(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := second.Ready(t.Context()); problem(err) != domain.RouteNotShared || strings.Contains(err.Error(), "MARKER") {
		t.Errorf("in the end: %v", err)
	}
	if err := New(Options{Name: "home", Folder: filepath.Join(folder, "home.lock"), Route: first.opts.Route, Front: first.opts.Front}).Ready(t.Context()); problem(err) != domain.RouteNotShared {
		t.Errorf("a folder that cannot be made: %v", err)
	}
}
