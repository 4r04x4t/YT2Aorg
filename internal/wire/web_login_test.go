package wire

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/webstate"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
)

// announced pretends that a server runs on dir.
func announced(t *testing.T, dir string, server webstate.Server) {
	t.Helper()
	state, err := webstate.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	release, err := state.Lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { release(); _ = state.Close() })
	if err := state.Announce(server); err != nil {
		t.Fatal(err)
	}
}

func logins(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "web", "logins"))
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func problemOf(t *testing.T, err error) cli.WebLoginProblem {
	t.Helper()
	var problem *cli.WebLoginProblem
	if !errors.As(err, &problem) {
		t.Fatalf("err = %v", err)
	}
	return *problem
}

func TestWebLoginNeedsARunningServer(t *testing.T) {
	s := newWebServer(t)
	s.w.sys.Host.Executable = func() (string, error) { return "/opt/yt2aorg", nil }
	s.w.sys.Host.UserID = func() int { return 1000 }
	s.w.sys.Host.Owner = func(string) (owner, error) { return owner{user: 1000}, nil }
	home := s.w.sys.Getenv("YT2AORG_HOME")
	_, err := s.w.webLogin(t.Context(), s.cfg, s.paths)
	problem := problemOf(t, err)
	if problem.Reason != cli.WebLoginNotRunning || problem.Path != s.paths.Data || problem.Service != "" ||
		problem.Command != "env YT2AORG_HOME="+shellQuote(home)+" /opt/yt2aorg serve" && runtime.GOOS != "windows" {
		t.Errorf("problem = %+v", problem)
	}
	if _, err := os.Stat(s.paths.Data); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the question created files: %v", err)
	}
	service := t.TempDir()
	s.w.sys.Host.ServiceDirs = []string{"/none", service}
	if _, err = s.w.webLogin(t.Context(), s.cfg, s.paths); problemOf(t, err).Service != "sudo /opt/yt2aorg web login" {
		t.Errorf("problem = %+v", problemOf(t, err))
	}
	off := s.cfg
	off.Web.Enabled = false
	if _, err = s.w.webLogin(t.Context(), off, s.paths); problemOf(t, err).Reason != cli.WebLoginOff {
		t.Errorf("problem = %+v", problemOf(t, err))
	}
	// A crashed server leaves its description, but no lock.
	state, err := webstate.Open(s.paths.Data, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.Close() }()
	if err := state.Announce(webstate.Server{Listen: "127.0.0.1:8091"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.w.webLogin(t.Context(), s.cfg, s.paths); problemOf(t, err).Reason != cli.WebLoginNotRunning || logins(t, s.paths.Data) != 0 {
		t.Errorf("after a crash = %+v", problemOf(t, err))
	}
}

func TestWebLoginWithAPublicAddress(t *testing.T) {
	s := newWebServer(t)
	announced(t, s.paths.Data, webstate.Server{Listen: "127.0.0.1:8091", Base: "https://archive.example.org", Public: true, LoginSeconds: 300})
	link, err := s.w.webLogin(t.Context(), s.cfg, s.paths)
	if err != nil || link.Minutes != 5 || link.Tunnel != "" || !strings.HasPrefix(link.URL, "https://archive.example.org/login#t=") {
		t.Errorf("link = %+v %v", link, err)
	}
}

// TestRootBecomesTheOwnerFirst makes sure that root touches no file of the
// service: whoever took it over could lead the write anywhere.
func TestRootBecomesTheOwnerFirst(t *testing.T) {
	s := newWebServer(t)
	service := t.TempDir()
	announced(t, service, webstate.Server{Listen: "127.0.0.1:8091", Base: "http://127.0.0.1:8091", LoginSeconds: 600})
	var became []owner
	me := 0
	host := &s.w.sys.Host
	host.ServiceDirs = []string{service}
	host.Executable = func() (string, error) { return "/usr/local/bin/yt2aorg", nil }
	host.UserID = func() int { return me }
	host.UserName = func(id int) string { return map[int]string{0: "root", 998: "yt2aorg"}[id] }
	host.Owner = func(path string) (owner, error) {
		if path == service {
			return owner{user: 998, group: 997}, nil
		}
		return owner{}, os.ErrNotExist
	}
	host.Become = func(who owner) error {
		if logins(t, service) != 0 {
			t.Error("root wrote into the directory of the service")
		}
		became, me = append(became, who), who.user
		return nil
	}
	link, err := s.w.webLogin(t.Context(), s.cfg, s.paths)
	if err != nil || !slices.Equal(became, []owner{{998, 997}}) || logins(t, service) != 1 || link.Tunnel == "" {
		t.Fatalf("link = %+v %v, became %v", link, err, became)
	}

	me = 0
	host.Become = func(owner) error { return errors.New("not permitted") }
	host.LookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	s.w.sys.GOOS = "linux"
	_, err = s.w.webLogin(t.Context(), s.cfg, s.paths)
	problem := problemOf(t, err)
	if want := "cd / && sudo -u yt2aorg env HOME=" + service + " YT2AORG_HOME=" + service + " /usr/local/bin/yt2aorg web login"; problem.Reason != cli.WebLoginOtherUser ||
		problem.Path != service || problem.Command != want || logins(t, service) != 1 {
		t.Errorf("problem = %+v", problem)
	}

	// Anybody else only gets the command.
	me = 1000
	paths := s.paths
	paths.Data = service
	if _, err = s.w.webLogin(t.Context(), s.cfg, paths); problemOf(t, err).Command != "sudo /usr/local/bin/yt2aorg web login" {
		t.Errorf("problem = %+v", problemOf(t, err))
	}
	host.ServiceDirs = []string{"/none"}
	if _, err = s.w.webLogin(t.Context(), s.cfg, paths); problemOf(t, err).Command != "sudo env YT2AORG_HOME="+service+" /usr/local/bin/yt2aorg web login" {
		t.Errorf("problem = %+v", problemOf(t, err))
	}
	host.Owner = func(string) (owner, error) { return owner{}, errors.New("no permission") }
	if _, err = s.w.webLogin(t.Context(), s.cfg, paths); err == nil {
		t.Error("an unknown owner is ignored")
	}
}

func TestRootWithoutARunningService(t *testing.T) {
	s := newWebServer(t)
	service := t.TempDir()
	host := &s.w.sys.Host
	host.ServiceDirs, s.w.sys.GOOS = []string{service}, "linux"
	host.UserID = func() int { return 0 }
	host.Owner = func(string) (owner, error) { return owner{}, nil }
	host.LookPath = func(string) (string, error) { return "", errors.New("not found") }
	_, err := s.w.webLogin(t.Context(), s.cfg, s.paths)
	if problem := problemOf(t, err); problem.Reason != cli.WebLoginNotRunning || problem.Path != service || !strings.HasSuffix(problem.Command, "yt2aorg start") && !strings.HasSuffix(problem.Command, "start yt2aorg") {
		t.Errorf("problem = %+v", problem)
	}
	// Root with a server of its own means that one.
	announced(t, s.paths.Data, webstate.Server{Listen: "127.0.0.1:8091", Base: "http://127.0.0.1:8091", LoginSeconds: 600})
	if link, err := s.w.webLogin(t.Context(), s.cfg, s.paths); err != nil || link.URL == "" || logins(t, s.paths.Data) != 1 {
		t.Errorf("link = %+v %v", link, err)
	}
	for goos, want := range map[string]string{"freebsd": "service yt2aorg start", "linux": "rc-service yt2aorg start"} {
		here := testPlace(0, "root", nil)
		here.goos = goos
		if got := here.startService(func(string) bool { return false }); got != want {
			t.Errorf("%s: %s", goos, got)
		}
	}
	if got := testPlace(1000, "anna", nil, "sudo").startService(func(string) bool { return true }); got != "sudo systemctl start yt2aorg" {
		t.Errorf("systemd: %s", got)
	}
}

func TestHostOfThisComputer(t *testing.T) {
	t.Parallel()

	host := (&wiring{}).host()
	wantEqual(t, "directories of a service", len(host.ServiceDirs), 2)
	wantEqual(t, "name of nobody", host.UserName(1<<30), "")
	wantEqual(t, "a program that does not exist", samePath("/none", "/none"), false)
	wantEqual(t, "a directory that does not exist", existingDir("/none"), false)
	here := (&wiring{sys: System{GOOS: "linux", Getenv: func(string) string { return "" }, Home: os.UserHomeDir}}).place()
	wantEqual(t, "this program is known", here.executable != "", true)
}

func TestOwnerOfADirectory(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("there are no owners in the sense of Unix")
	}
	host := (&wiring{}).host()
	who, err := host.Owner(t.TempDir())
	wantErr(t, "own directory", err, nil)
	wantEqual(t, "owner", who.user, os.Getuid())
	_, err = host.Owner("/does/not/exist")
	wantErr(t, "unknown directory", err, os.ErrNotExist)
	// Becoming somebody else fails without the rights of root, and leaves this
	// process as it is.
	if os.Getuid() != 0 && host.Become(owner{user: 1, group: 1}) == nil {
		t.Error("this process became somebody else")
	}
}
