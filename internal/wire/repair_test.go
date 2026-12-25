package wire

import (
	"errors"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// testPlace is a Linux server with the programs in has.
func testPlace(userID int, user string, env map[string]string, has ...string) place {
	return place{
		goos: "linux", userID: userID, userName: user, home: "/home/" + user, executable: "/opt/yt2aorg/yt2aorg",
		getenv: func(name string) string { return env[name] },
		lookPath: func(name string) (string, error) {
			if slices.Contains(has, name) {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
	}
}

func TestCommandsForThisServer(t *testing.T) {
	t.Parallel()

	service := map[string]string{"YT2AORG_HOME": "/var/lib/yt2aorg", "IA_CONFIG_FILE": "/var/lib/yt2aorg/ia.ini"}
	account := func(has ...string) place {
		p := testPlace(998, "yt2aorg", service, has...)
		p.home, p.executable, p.onPath = "/var/lib/yt2aorg", "/usr/local/bin/yt2aorg", true
		return p
	}
	onPath := testPlace(1000, "anna", nil)
	onPath.onPath = true
	odd := testPlace(1000, "anna", map[string]string{"YT2AORG_HOME": "/home/anna/my 'videos'"})
	numbered := account("sudo")
	numbered.userName = ""
	windows := testPlace(-1, "", map[string]string{"YT2AORG_HOME": `D:\Anna’s videos`})
	windows.goos, windows.executable = "windows", `C:\Program Files\yt2aorg.exe`
	for name, test := range map[string]struct {
		place place
		want  string
	}{
		"on the PATH":     {onPath, "yt2aorg setup --skip-keys"},
		"somewhere else":  {testPlace(1000, "anna", nil), "/opt/yt2aorg/yt2aorg setup --skip-keys"},
		"root":            {testPlace(0, "root", nil, "sudo"), "/opt/yt2aorg/yt2aorg setup --skip-keys"},
		"only a key file": {testPlace(1000, "anna", map[string]string{"IA_CONFIG_FILE": "/x"}), "/opt/yt2aorg/yt2aorg setup --skip-keys"},
		"own folder":      {odd, `env YT2AORG_HOME='/home/anna/my '\''videos'\''' /opt/yt2aorg/yt2aorg setup --skip-keys`},
		"service": {account("sudo", "runuser"), "cd / && sudo -u yt2aorg env HOME=/var/lib/yt2aorg YT2AORG_HOME=/var/lib/yt2aorg " +
			"IA_CONFIG_FILE=/var/lib/yt2aorg/ia.ini /usr/local/bin/yt2aorg setup --skip-keys"},
		"service without sudo": {account("runuser"), "cd / && runuser -u yt2aorg -- env HOME=/var/lib/yt2aorg YT2AORG_HOME=/var/lib/yt2aorg " +
			"IA_CONFIG_FILE=/var/lib/yt2aorg/ia.ini /usr/local/bin/yt2aorg setup --skip-keys"},
		"service on FreeBSD": {account(), "cd / && su -m yt2aorg -c 'env HOME=/var/lib/yt2aorg YT2AORG_HOME=/var/lib/yt2aorg " +
			"IA_CONFIG_FILE=/var/lib/yt2aorg/ia.ini /usr/local/bin/yt2aorg setup --skip-keys'"},
		"account without a name": {numbered, "cd / && sudo -u '#998' env HOME=/var/lib/yt2aorg YT2AORG_HOME=/var/lib/yt2aorg " +
			"IA_CONFIG_FILE=/var/lib/yt2aorg/ia.ini /usr/local/bin/yt2aorg setup --skip-keys"},
		"Windows": {windows, `$env:YT2AORG_HOME='D:\Anna’’s videos'; & 'C:\Program Files\yt2aorg.exe' setup --skip-keys`},
	} {
		if got := test.place.command("setup", "--skip-keys"); got != test.want {
			t.Errorf("%s\n got %s\nwant %s", name, got, test.want)
		}
	}
	if got := account("sudo").login(); got != "sudo /usr/local/bin/yt2aorg web login" {
		t.Errorf("login of a service = %s", got)
	}
	if got := onPath.login(); got != "yt2aorg web login" {
		t.Errorf("login = %s", got)
	}
	service["INVOCATION_ID"] = "x"
	if got := account("sudo").restart(); got != "sudo systemctl restart yt2aorg" {
		t.Errorf("restart = %s", got)
	}
	if got := onPath.restart(); got != "" {
		t.Errorf("restart by hand = %s", got)
	}
	openRC := testPlace(100, "yt2aorg", map[string]string{"RC_SVCNAME": "yt2aorg"})
	if got := openRC.restart(); got != "rc-service yt2aorg restart" {
		t.Errorf("restart with OpenRC = %s", got)
	}
	if got := testPlace(100, "yt2aorg", nil).restart(); got != "" {
		t.Errorf("restart of an unknown service = %s", got)
	}
}

func TestFFmpegCommand(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		place place
		want  []string
	}{
		{testPlace(1000, "anna", nil, "sudo", "apt"), []string{"sudo apt update && sudo apt install -y ffmpeg"}},
		{testPlace(0, "root", nil, "sudo", "apt"), []string{"apt update && apt install -y ffmpeg"}},
		{testPlace(1000, "anna", nil, "apt"), []string{"apt update && apt install -y ffmpeg"}},
		{testPlace(1000, "anna", nil, "sudo", "dnf"), []string{"sudo dnf install -y ffmpeg-free"}},
		{testPlace(0, "root", nil, "apk"), []string{"apk add ffmpeg"}},
	} {
		if got := test.place.ffmpeg(); !slices.Equal(got, test.want) {
			t.Errorf("got %q, want %q", got, test.want)
		}
	}
	if got := testPlace(1000, "anna", nil, "apt", "dnf").ffmpeg(); len(got) != 4 {
		t.Errorf("several package managers: %q", got)
	}
	brew := testPlace(1000, "anna", nil, "sudo")
	brew.goos = "darwin"
	if got := brew.ffmpeg(); !slices.Equal(got, []string{"brew install ffmpeg"}) {
		t.Errorf("macOS: %q", got)
	}
}

// The page shows these commands next to the explanation of a job.
func TestCommandsThatRepairAJob(t *testing.T) {
	t.Parallel()

	job := domain.Job{ID: "0a1b", URL: "https://www.youtube.com/watch?v=x", Identifier: "youtube-x"}
	here := testPlace(1000, "anna", nil)
	watched := job
	watched.Options.Source, watched.UserID = "UCabc", 42
	for _, tt := range []struct {
		job           domain.Job
		problem, want string
	}{
		{job, app.ProblemIncompleteItem, "jobs retry --item-is-mine 0a1b"},
		{job, app.ProblemSideFiles, "jobs retry --item-is-mine 0a1b"},
		{job, app.ProblemUnprovenItem, "jobs retry --item-is-mine 0a1b"},
		{job, "age", "sessions add cookies.txt --site youtube.com --age-verified"},
		{job, app.ProblemSessionLogin, "sessions add cookies.txt --site youtube.com"},
		{job, "bot_check", "sessions add cookies.txt --site youtube.com"},
		{watched, app.ProblemSessionMember, "sessions add cookies.txt --site youtube.com --member --user 42"},
		{job, app.ProblemKeptPrivate, "private publish youtube-x"},
		{domain.Job{}, app.ProblemKeptPrivate, "private list"},
		{job, app.ProblemMembersOnly, "channels set all --members-only keep-private"},
		{watched, app.ProblemPrivate, "channels set UCabc --members-only keep-private"},
	} {
		if got := here.job(tt.job, tt.problem); got != "/opt/yt2aorg/yt2aorg "+tt.want {
			t.Errorf("%s: %s", tt.problem, got)
		}
	}
	if got := here.job(job, app.ProblemUnverified); got != "" {
		t.Errorf("an old rule needs no command: %s", got)
	}
	// The name of a site comes from a stranger, too.
	job.URL = "https://a$(id)&b.example/x"
	if got := here.job(job, app.ProblemSessionAge); !strings.Contains(got, "$(id)&b.example' ") {
		t.Errorf("the name of the site is not quoted: %s", got)
	}
	job.URL = "https://www.youtube.com/watch?v=x"
	// The account of the service cannot read the folder of the administrator.
	service := testPlace(998, "yt2aorg", nil, "sudo")
	got := service.job(job, app.ProblemSessionLogin)
	if !strings.HasPrefix(got, "cat cookies.txt | (cd / && sudo -u yt2aorg env ") || !strings.HasSuffix(got, " sessions add - --site youtube.com)") {
		t.Errorf("service: %s", got)
	}
}

// A link comes from a stranger, and the user copies the command into a shell.
func TestLinksInCommandsCannotRunAnything(t *testing.T) {
	t.Parallel()

	const evil = "https://videos.example/?x='; calc; '’;calc;’‘$(id)`id`\n\u202e&y=\"%"
	here := testPlace(1000, "anna", nil)
	command := here.command("jobs", "add", plainLink(evil))
	if !strings.HasPrefix(command, "/opt/yt2aorg/yt2aorg jobs add 'https://videos.example/?x='\\'';%20calc;") {
		t.Errorf("command = %s", command)
	}
	for _, r := range command {
		if r < 0x20 || r > 0x7e {
			t.Errorf("the command contains %U", r)
		}
	}
	windows := here
	windows.goos = "windows"
	if got := windows.command("jobs", "add", plainLink(evil)); !strings.Contains(got, "'https://videos.example/?x='';%20calc;%20''%E2%80%99;calc;") {
		t.Errorf("PowerShell = %s", got)
	}
	if runtime.GOOS == "windows" {
		return
	}
	shell, err := exec.LookPath("/bin/sh")
	if err != nil {
		t.Skip("no shell")
	}
	for _, value := range []string{"plain", "a b", "it's", "’‘", "$(id) `id`", "line\nbreak", "-n", `back\slash`, "", "*", plainLink(evil)} {
		out, err := exec.Command(shell, "-c", "printf %s "+shellQuote(value)).Output() // #nosec G204 -- this is what the test is about
		if err != nil || string(out) != value {
			t.Errorf("the shell reads %q as %q, %v", value, out, err)
		}
	}
	out, err := exec.Command(shell, "-c", strings.Replace(command, "/opt/yt2aorg/yt2aorg", "printf '%s|'", 1)).Output() // #nosec G204
	if err != nil || string(out) != "jobs|add|"+plainLink(evil)+"|" {
		t.Errorf("the shell runs %q, %v", out, err)
	}
}

func TestTunnelCommand(t *testing.T) {
	t.Parallel()

	const start = "ssh -o ExitOnForwardFailure=yes -o ServerAliveInterval=30 -L "
	for name, test := range map[string]struct {
		listen  string
		env     map[string]string
		want    string
		unknown bool
	}{
		"SSH session": {"127.0.0.1:8091", map[string]string{"SSH_CONNECTION": "198.51.100.7 50000 203.0.113.10 22", "USER": "root"},
			"8091:127.0.0.1:8091 root@203.0.113.10", false},
		"another port and sudo": {"127.0.0.1:9000", map[string]string{"SSH_CONNECTION": "198.51.100.7 50000 203.0.113.10 2222", "USER": "root", "SUDO_USER": "anna"},
			"9000:127.0.0.1:9000 -p 2222 anna@203.0.113.10", false},
		"IPv6": {"[::1]:8091", map[string]string{"SSH_CONNECTION": "2001:db8::7 50000 2001:db8::1 22", "USER": "root"},
			"8091:[::1]:8091 root@2001:db8::1", false},
		"no session":       {"localhost:8091", map[string]string{"USER": "yt2aorg"}, "8091:localhost:8091 SERVER", true},
		"internal address": {"127.0.0.1:8091", map[string]string{"SSH_CONNECTION": "1.2.3.4 5 10.0.0.4 22", "USER": "root"}, "8091:127.0.0.1:8091 SERVER", true},
		"shared address":   {"127.0.0.1:8091", map[string]string{"SSH_CONNECTION": "1.2.3.4 5 100.64.0.4 22", "USER": "root"}, "8091:127.0.0.1:8091 SERVER", true},
		"loopback":         {"127.0.0.1:8091", map[string]string{"SSH_CONNECTION": "1.2.3.4 5 127.0.0.1 22", "USER": "root"}, "8091:127.0.0.1:8091 SERVER", true},
		"unique local":     {"127.0.0.1:8091", map[string]string{"SSH_CONNECTION": "::1 5 fd00::1 22", "USER": "root"}, "8091:127.0.0.1:8091 SERVER", true},
		"strange user":     {"127.0.0.1:8091", map[string]string{"SSH_CONNECTION": "1.2.3.4 5 203.0.113.10 22", "USER": "-oProxyCommand=x"}, "8091:127.0.0.1:8091 SERVER", true},
		"strange session":  {"127.0.0.1:8091", map[string]string{"SSH_CONNECTION": "a b $(id) 22", "USER": "root"}, "8091:127.0.0.1:8091 SERVER", true},
	} {
		got, unknown := webTunnel(test.listen, func(name string) string { return test.env[name] })
		if got != start+test.want || unknown != test.unknown {
			t.Errorf("%s\n got %s (%v)\nwant %s", name, got, unknown, start+test.want)
		}
	}
}

func TestEditCommand(t *testing.T) {
	t.Parallel()

	windows := testPlace(-1, "", nil)
	windows.goos = "windows"
	service := testPlace(998, "yt2aorg", nil, "sudo", "nano", "vi")
	for name, test := range map[string]struct {
		place  place
		file   string
		exists bool
		want   string
	}{
		"exists":     {testPlace(0, "root", nil, "vi", "nano"), "/root/.config/yt2aorg/config.yaml", true, "nano /root/.config/yt2aorg/config.yaml"},
		"new":        {testPlace(1000, "a", nil, "nano"), "/home/a b/c.yaml", false, "mkdir -p '/home/a b' && nano '/home/a b/c.yaml'"},
		"no nano":    {testPlace(0, "root", nil, "vi"), "/c.yaml", true, "vi /c.yaml"},
		"no editor":  {testPlace(0, "root", nil), "/c.yaml", true, ""},
		"service":    {service, "/var/lib/yt2aorg/config.yaml", true, "sudo nano /var/lib/yt2aorg/config.yaml"},
		"Windows":    {windows, `C:\Users\Anna K\AppData\Roaming\yt2aorg\config.yaml`, true, `notepad 'C:\Users\Anna K\AppData\Roaming\yt2aorg\config.yaml'`},
		"new, there": {windows, `C:\a\config.yaml`, false, `New-Item -ItemType Directory -Force 'C:\a' | Out-Null; notepad 'C:\a\config.yaml'`},
	} {
		if got := test.place.edit(test.file, test.exists); got != test.want {
			t.Errorf("%s\n got %s\nwant %s", name, got, test.want)
		}
	}
}

// The start output goes into the log of a service. A shorter command than the
// one of the setup page would set up somebody else.
func TestHintsAreCompleteCommands(t *testing.T) {
	s := newWebServer(t)
	service := t.TempDir()
	host := &s.w.sys.Host
	host.ServiceDirs = []string{service}
	host.Executable = func() (string, error) { return "/usr/local/bin/yt2aorg", nil }
	host.LookPath = func(name string) (string, error) {
		if name == "sudo" || name == "apt" {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
	host.UserName = func(id int) string { return map[int]string{998: "yt2aorg"}[id] }
	host.Owner = func(string) (owner, error) { return owner{user: 998, group: 998}, nil }
	s.w.sys.GOOS = "linux"
	account := "cd / && sudo -u yt2aorg env HOME=" + service + " YT2AORG_HOME=" + service + " IA_CONFIG_FILE=" + service + "/ia.ini /usr/local/bin/yt2aorg "

	// Root is told about the service.
	host.UserID = func() int { return 0 }
	if got := s.w.serviceCommand(s.paths, "setup"); got != account+"setup" {
		t.Errorf("command for the service = %s", got)
	}
	own := s.paths
	own.Data = service
	if got := s.w.serviceCommand(own, "setup"); got != "" {
		t.Errorf("the service is told about itself: %s", got)
	}

	// The service names its own complete commands.
	getenv := s.w.sys.Getenv
	host.UserID = func() int { return 998 }
	s.w.sys.Home = func() (string, error) { return service, nil }
	s.w.sys.Getenv = func(name string) string {
		switch name {
		case "YT2AORG_HOME":
			return service
		case "IA_CONFIG_FILE":
			return service + "/ia.ini"
		}
		return getenv(name)
	}
	hints := func() map[string]string {
		t.Helper()
		status, err := s.w.serverStatus(t.Context(), s.cfg, own)
		if err != nil {
			t.Fatal(err)
		}
		hints := map[string]string{"jobs": status.JobsCommand}
		for _, check := range status.Checks {
			hints[check.Name] = check.Hint
			if strings.Contains(check.Detail+check.Hint, "cli.part") || strings.Contains(check.Detail+check.Hint, "{") {
				t.Errorf("text without a translation: %+v", check)
			}
		}
		return hints
	}
	got := hints()
	for name, want := range map[string]string{
		"yt-dlp": account + "setup --skip-keys", "deno": account + "setup --skip-keys", "jobs": account + "jobs add",
		"ffmpeg":                "sudo apt update && sudo apt install -y ffmpeg",
		"Internet Archive keys": "web interface under Settings → archive.org keys, or run this command: " + account + "setup --skip-tools",
	} {
		if !strings.Contains(got[name], want) {
			t.Errorf("%s: %s\nwant %s", name, got[name], want)
		}
	}
	s.cfg.Web.Enabled = false
	if got := hints()["Internet Archive keys"]; strings.Contains(got, "web interface") || !strings.Contains(got, account+"setup --skip-tools") {
		t.Errorf("keys without the web interface: %s", got)
	}
}
