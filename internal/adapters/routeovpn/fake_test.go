//go:build linux

package routeovpn

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// fakeOpenVPN is the first argument that turns the program of this test into an openvpn.
const fakeOpenVPN = "fake-openvpn"

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == fakeOpenVPN {
		os.Exit(playOpenVPN(os.Args[2], os.Args[3:]))
	}
	os.Exit(m.Run())
}

// script says how the fake openvpn behaves. It is read again at every start.
type script struct {
	Version  string // the first line of --version
	Refuse   bool   // it ends while it reads the profile
	Mute     bool   // it never connects to the management socket
	Lines    []string
	Then     string // "wait", "exit" or "deaf": wait, but ignore the end
	Later    []string
	Continue string // the name of a file: Later comes when it exists
}

// started is what the fake openvpn saw.
type started struct {
	Args, Env []string
	Profile   string
	Heard     []string
}

const (
	hello     = ">INFO:OpenVPN Management Interface Version 5 -- type 'help' for more info"
	holding   = ">HOLD:Waiting for hold release:0"
	needLogin = ">PASSWORD:Need 'Auth' username/password"
	pushing   = ">LOG:1766650000,,PUSH: Received control message: 'PUSH_REPLY,redirect-gateway def1,dhcp-option DNS 10.9.0.53,route-gateway 10.8.0.1,ifconfig 10.8.0.2 255.255.255.0'"
	assigned  = ">STATE:1766650000,ASSIGN_IP,,10.8.0.2,,,,"
	connected = ">STATE:1766650000,CONNECTED,SUCCESS,10.8.0.2,192.0.2.7,1194,,"
	restarts  = ">STATE:1766650000,RECONNECTING,%s,,,,,"
)

// playOpenVPN does what the script in folder says. "?" as a line waits for a command.
func playOpenVPN(folder string, args []string) int {
	var s script
	text, err := os.ReadFile(filepath.Join(folder, "script")) // #nosec G304 G703 -- a file of the test
	if err != nil || json.Unmarshal(text, &s) != nil {
		return 9
	}
	if slices.Contains(args, "--version") {
		fmt.Println(s.Version)
		return 1 // as old versions do
	}
	profile, _ := os.ReadFile("/dev/stdin")
	f := &player{script: s, saw: started{Args: args, Env: os.Environ(), Profile: string(profile)}}
	defer func() {
		text, _ := json.Marshal(f.saw)
		_ = os.WriteFile(filepath.Join(folder, fmt.Sprintf("saw-%d", time.Now().UnixNano())), text, 0o600) // #nosec G703 -- as above
	}()
	if s.Refuse {
		return 1
	}
	if s.Mute {
		time.Sleep(time.Hour)
	}
	if s.Then == "deaf" {
		signal.Ignore(syscall.SIGTERM)
	}
	if f.conn, err = net.Dial("unix", args[slices.Index(args, "--management")+1]); err != nil { // #nosec G704 -- the socket of the test
		return 1
	}
	f.commands = bufio.NewScanner(f.conn)
	f.play()
	return 0
}

// player is a fake openvpn that has begun to talk.
type player struct {
	script
	saw      started
	conn     net.Conn
	commands *bufio.Scanner
}

func (f *player) play() {
	if !f.say(f.Lines) || f.Then == "exit" {
		return
	}
	if len(f.Later) > 0 {
		for range 1000 {
			if _, err := os.Stat(f.Continue); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !f.say(f.Later) {
			return
		}
	}
	for f.hear() { //nolint:revive // it listens until the end
	}
	if f.Then == "deaf" {
		time.Sleep(time.Hour)
	}
}

func (f *player) hear() (more bool) {
	if !f.commands.Scan() {
		return false
	}
	f.saw.Heard = append(f.saw.Heard, f.commands.Text())
	return f.commands.Text() != "signal SIGTERM"
}

func (f *player) say(lines []string) (more bool) {
	for _, line := range lines {
		if line != "?" {
			_, _ = io.WriteString(f.conn, line+"\r\n")
		} else if !f.hear() {
			return false
		}
	}
	return true
}

// openvpn is a folder with the script and the notes of a fake openvpn.
type openvpn struct {
	t      *testing.T
	folder string
}

func newOpenVPN(t *testing.T, s script) *openvpn {
	t.Helper()
	f := &openvpn{t: t, folder: t.TempDir()}
	f.plays(s)
	return f
}

func (f *openvpn) plays(s script) {
	f.t.Helper()
	if s.Version == "" {
		s.Version = "OpenVPN 2.7.10 [git:makepkg/fa51f369c5180627+] x86_64-pc-linux-gnu"
	}
	s.Continue = filepath.Join(f.folder, "go")
	text, err := json.Marshal(s)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.folder, "script"), text, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// goOn lets the fake openvpn say what comes later.
func (f *openvpn) goOn() {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.folder, "go"), nil, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// saw returns what every openvpn that has ended noted.
func (f *openvpn) saw() (all []started) {
	f.t.Helper()
	files, err := filepath.Glob(filepath.Join(f.folder, "saw-*"))
	if err != nil {
		f.t.Fatal(err)
	}
	slices.Sort(files)
	for _, file := range files {
		text, err := os.ReadFile(file) // #nosec G304 -- a file of the test
		if err != nil {
			f.t.Fatal(err)
		}
		var one started
		if err := json.Unmarshal(text, &one); err != nil {
			f.t.Fatal(err)
		}
		all = append(all, one)
	}
	return all
}

// computer is an operating system without a device: what enters the tunnel comes to
// Reach. It is safe for concurrent use.
type computer struct {
	mu       sync.Mutex
	lacks    domain.RouteProblem
	inUse    []netip.Addr
	noDevice error
	raised   []string
	gone     bool
	// reach maps an address in the tunnel to one on this computer.
	reach map[string]string
	asked []string
}

func (c *computer) missing() domain.RouteProblem {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lacks
}

func (c *computer) prepare(*exec.Cmd) {}

func (c *computer) taken(address netip.Addr) bool { return slices.Contains(c.inUse, address) }

func (c *computer) raise(device string, address netip.Addr, mtu int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.raised = append(c.raised, fmt.Sprintf("%s %s %d", device, address, mtu))
	return c.noDevice
}

func (c *computer) exists(string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.gone
}

func (c *computer) dial(ctx context.Context, _, network string, address netip.AddrPort) (net.Conn, error) {
	c.mu.Lock()
	target := c.reach[address.String()]
	c.asked = append(c.asked, network+" "+address.String())
	c.mu.Unlock()
	if target == "" {
		return nil, errors.New("nobody is there")
	}
	return (&net.Dialer{}).DialContext(ctx, network, target)
}
