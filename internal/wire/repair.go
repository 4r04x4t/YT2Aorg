package wire

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/tools"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const serviceName = "yt2aorg"

// place is what a command has to repeat so that it does the same as the running
// server: who runs it and where its files are. The commands are copied into a
// terminal, so every value in them is quoted.
type place struct {
	goos       string
	userID     int
	userName   string
	home       string
	executable string
	// onPath reports that typing the bare name starts this program.
	onPath   bool
	getenv   func(string) string
	lookPath func(string) (string, error)
}

func (w *wiring) place() place {
	host := w.host()
	p := place{goos: w.sys.GOOS, userID: host.UserID(), getenv: w.sys.Getenv, lookPath: host.LookPath}
	if p.userID >= 0 {
		p.userName = host.UserName(p.userID)
	}
	p.home, _ = w.sys.Home()
	p.executable = serviceName
	if path, err := host.Executable(); err == nil {
		p.executable = path
	}
	if found, err := host.LookPath(serviceName); err == nil {
		p.onPath = samePath(found, p.executable)
	}
	return p
}

// service reports a server that runs as an account for services, to which
// nobody can log in.
func (p place) service() bool {
	if p.goos == "windows" {
		return false
	}
	return p.userName == serviceName || p.goos == "linux" && p.userID > 0 && p.userID < 1000
}

func (p place) has(program string) bool {
	_, err := p.lookPath(program)
	return err == nil
}

// sudo returns the prefix for a command that needs root. Small servers often
// have no sudo, and whoever logs in there is root.
func (p place) sudo() string {
	if p.goos == "windows" || p.userID == 0 || !p.has("sudo") {
		return ""
	}
	return "sudo "
}

// command returns the complete command line that runs yt2aorg with args like
// this server.
func (p place) command(args ...string) string {
	if p.goos == "windows" {
		return p.windowsCommand(args)
	}
	program := p.executable
	if p.onPath {
		program = serviceName
	}
	if p.service() {
		return p.asAccount(args...)
	}
	words := append([]string{shellQuote(program)}, quoteAll(args, shellQuote)...)
	if environment := p.environment(false); len(environment) > 0 {
		words = append(append([]string{"env"}, environment...), words...)
	}
	return strings.Join(words, " ")
}

// asAccount returns the command line that runs yt2aorg as the user of this
// place, for somebody who may become root.
func (p place) asAccount(args ...string) string {
	words := append(append([]string{"env"}, p.environment(true)...), shellQuote(p.executable))
	line, account := strings.Join(append(words, quoteAll(args, shellQuote)...), " "), shellQuote(p.userName)
	if p.userName == "" {
		account = fmt.Sprintf("'#%d'", p.userID)
	}
	// The account may not enter the folder of the person who types.
	switch {
	case p.has("sudo"):
		return "cd / && sudo -u " + account + " " + line
	case p.has("runuser"):
		return "cd / && runuser -u " + account + " -- " + line
	default:
		return "cd / && su -m " + account + " -c " + shellQuote(line)
	}
}

// environment lists the variables that decide where the files are.
func (p place) environment(withHome bool) []string {
	var words []string
	if withHome {
		words = append(words, "HOME="+shellQuote(p.home))
	}
	home := p.getenv("YT2AORG_HOME")
	if home != "" {
		words = append(words, "YT2AORG_HOME="+shellQuote(home))
	}
	if keys := p.getenv("IA_CONFIG_FILE"); keys != "" && (home != "" || withHome) {
		words = append(words, "IA_CONFIG_FILE="+shellQuote(keys))
	}
	return words
}

func (p place) windowsCommand(args []string) string {
	words := quoteAll(args, powerShellQuote)
	if p.onPath {
		words = append([]string{serviceName}, words...)
	} else {
		words = append([]string{"&", powerShellAlways(p.executable)}, words...)
	}
	line := strings.Join(words, " ")
	if keys := p.getenv("IA_CONFIG_FILE"); keys != "" && p.getenv("YT2AORG_HOME") != "" {
		line = "$env:IA_CONFIG_FILE=" + powerShellAlways(keys) + "; " + line
	}
	if home := p.getenv("YT2AORG_HOME"); home != "" {
		line = "$env:YT2AORG_HOME=" + powerShellAlways(home) + "; " + line
	}
	return line
}

// login is the command that prints a login link. It is short, because
// `web login` finds the service by itself.
func (p place) login() string {
	if p.service() {
		return p.sudo() + shellQuote(p.executable) + " web login"
	}
	return p.command("web", "login")
}

// restart is the command that restarts this server, or "" when it is not known
// who started it.
func (p place) restart() string {
	switch {
	case !p.service():
		return ""
	case p.getenv("INVOCATION_ID") != "":
		return p.sudo() + "systemctl restart " + serviceName
	case p.getenv("RC_SVCNAME") != "":
		return p.sudo() + "rc-service " + serviceName + " restart"
	default:
		return ""
	}
}

// edit is the command that opens the configuration file, and creates it before
// when there is none. It is empty when this computer has no known editor.
func (p place) edit(file string, exists bool) string {
	if p.goos == "windows" {
		command := "notepad " + powerShellQuote(file)
		if !exists {
			folder := file[:max(strings.LastIndexAny(file, `\/`), 0)]
			command = "New-Item -ItemType Directory -Force " + powerShellQuote(folder) + " | Out-Null; " + command
		}
		return command
	}
	for _, editor := range []string{"nano", "ee", "vi"} {
		if !p.has(editor) {
			continue
		}
		sudo := ""
		if p.service() {
			sudo = p.sudo()
		}
		command := sudo + editor + " " + shellQuote(file)
		if !exists {
			command = sudo + "mkdir -p " + shellQuote(path.Dir(file)) + " && " + command
		}
		return command
	}
	return ""
}

// startService is the command that starts the installed service.
func (p place) startService(exists func(string) bool) string {
	switch {
	case p.goos == "freebsd":
		return p.sudo() + "service " + serviceName + " start"
	case exists("/run/systemd/system"):
		return p.sudo() + "systemctl start " + serviceName
	default:
		return p.sudo() + "rc-service " + serviceName + " start"
	}
}

// ffmpeg returns the command of the package manager that this computer has, or
// all known ones when that is not clear.
func (p place) ffmpeg() []string {
	hints := tools.FFmpegHints(p.goos)
	var here, all []string
	for _, hint := range hints {
		command := strings.TrimPrefix(hint.Command, "sudo ")
		switch hint.Manager {
		case "apt":
			command = "apt update && " + p.sudo() + "apt install -y ffmpeg"
		case "dnf", "pkg":
			command = strings.Replace(command, " install ", " install -y ", 1)
		}
		if hint.Manager != "brew" && hint.Manager != "winget" {
			command = p.sudo() + command
		}
		all = append(all, command)
		if p.has(hint.Manager) {
			here = append(here, command)
		}
	}
	if len(here) == 1 {
		return here
	}
	return all
}

// communityCollection takes videos of everybody.
const communityCollection = "opensource_movies"

// job returns the command that solves the problem of one job, or "".
func (p place) job(job domain.Job, problem string) string {
	switch problem {
	case app.ProblemIncompleteItem, app.ProblemUnprovenItem, app.ProblemSideFiles:
		return p.command("jobs", "retry", "--item-is-mine", job.ID)
	case "age", app.ProblemSessionAge:
		return p.addLogin(job, "--age-verified")
	case app.ProblemSessionLogin, "bot_check", "rate_limited":
		return p.addLogin(job)
	case app.ProblemSessionMember:
		return p.addLogin(job, "--member")
	case "archive_access":
		if collection := job.Options.Collection; collection != "" && collection != communityCollection {
			return p.command("jobs", "change-collection", collection, communityCollection)
		}
		return ""
	case app.ProblemKeptPrivate:
		if job.Identifier != "" {
			return p.command("private", "publish", job.Identifier)
		}
		return p.command("private", "list")
	case app.ProblemMembersOnly, app.ProblemSubscribersOnly, app.ProblemPrivate, "access_unclear":
		// Only a watched channel is known here; "all" stands for every other one.
		channel := job.Options.Source
		if channel == "" {
			channel = "all"
		}
		return p.command("channels", "set", channel, "--members-only", string(domain.MembersKeepPrivate))
	default:
		return ""
	}
}

// addLogin returns the command that saves the login for the site of a job from the
// file cookies.txt in the folder where it is typed. The account of a service may not be
// allowed to read that folder, so it gets the content and not the name.
func (p place) addLogin(job domain.Job, flags ...string) string {
	const file = "cookies.txt"
	args := append([]string{"--site", app.SiteOf(job.URL)}, flags...)
	if job.UserID != 0 {
		args = append(args, "--user", strconv.FormatInt(job.UserID, 10))
	}
	if !p.service() {
		return p.command(append([]string{"sessions", "add", file}, args...)...)
	}
	return "cat " + file + " | (" + p.command(append([]string{"sessions", "add", "-"}, args...)...) + ")"
}

// plainLink encodes every byte of a link that is not a visible ASCII character.
// A shell would not mind most of them, but PowerShell ends a string at
// typographic quotes, too.
func plainLink(link string) string {
	var plain strings.Builder
	for at := range len(link) {
		if c := link[at]; c > 0x20 && c < 0x7f {
			plain.WriteByte(c)
		} else {
			fmt.Fprintf(&plain, "%%%02X", c)
		}
	}
	return plain.String()
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellQuote makes one word of value for a POSIX shell.
func shellQuote(value string) string {
	if plainWord.MatchString(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

var plainPowerShellWord = regexp.MustCompile(`^[A-Za-z0-9_./:=-]+$`)

// powerShellQuote makes one word of value for PowerShell, where a word may not
// begin with some characters and @ and % mean something.
func powerShellQuote(value string) string {
	if plainPowerShellWord.MatchString(value) {
		return value
	}
	return powerShellAlways(value)
}

// powerShellAlways quotes value for PowerShell, which takes five characters for
// a single quote.
func powerShellAlways(value string) string {
	return "'" + strings.NewReplacer("'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019",
		"\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b").Replace(value) + "'"
}

func quoteAll(values []string, quote func(string) string) []string {
	quoted := make([]string, len(values))
	for at, value := range values {
		quoted[at] = quote(value)
	}
	return quoted
}

// tunnelServer stands in a tunnel command for what the user types to log in.
const tunnelServer = "SERVER"

var loginName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// webTunnel returns the command that makes the web interface reachable from the
// user's own computer: the usual login plus the tunnel. The address and the user
// are only filled in when they are certain; otherwise unknown is true and the
// command ends with SERVER.
func webTunnel(listen string, getenv func(string) string) (command string, unknown bool) {
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		port = listen
	}
	// ExitOnForwardFailure tells when the port is taken on the user's computer;
	// otherwise the link would open whatever program is there.
	command = "ssh -o ExitOnForwardFailure=yes -o ServerAliveInterval=30 -L " + port + ":" + listen + " "
	address, sshPort, ok := sshServer(getenv("SSH_CONNECTION"))
	name := getenv("SUDO_USER")
	if name == "" {
		name = getenv("USER")
	}
	if !ok || !loginName.MatchString(name) {
		return command + tunnelServer, true
	}
	if sshPort != "22" {
		command += "-p " + sshPort + " "
	}
	return command + name + "@" + address, false
}

// sshServer reads the address that an SSH session was opened to. Many servers
// see only an internal address, which helps nobody outside.
func sshServer(connection string) (address, port string, ok bool) {
	fields := strings.Fields(connection)
	if len(fields) != 4 {
		return "", "", false
	}
	server, err := netip.ParseAddrPort(net.JoinHostPort(fields[2], fields[3]))
	if err != nil {
		return "", "", false
	}
	ip := server.Addr().Unmap()
	if ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
		return "", "", false
	}
	return ip.String(), fields[3], true
}

// loginLink is the address that a login link starts with; the secret follows
// behind #, so that no server log and no proxy ever sees it.
func loginLink(base, token string) string { return base + "/login#t=" + token }

// webBase is the address of the web interface in a browser.
func webBase(origin, listen string) string {
	if origin != "" {
		return origin
	}
	return "http://" + listen
}

// existingDir reports a directory, also one whose content is closed to this
// user.
func existingDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}
