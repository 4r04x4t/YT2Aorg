package routeovpn

import (
	"bufio"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// maxLine bounds a line of openvpn. What a server pushes is far shorter.
	maxLine   = 64 << 10
	longHold  = 5 * time.Second
	sendLimit = 5 * time.Second
	// pushText begins the line of the log with the settings that the server pushed.
	pushText = "PUSH: Received control message: '"
)

// talk is the conversation with openvpn over its management interface, see
// management-notes.txt of OpenVPN. The lines may hold secrets and texts of the server, so
// none of them is ever shown.
type talk struct {
	conn       net.Conn
	user, pass string
	// up is closed when the tunnel is there, and over when it can be used no more.
	up, over chan struct{}
	done     sync.WaitGroup

	mu      sync.Mutex // guards what follows, and writing
	address netip.Addr
	dns     []netip.Addr
	starts  int  // servers that were tried
	greeted bool // a server answered, and then the certificates or keys did not fit
	problem domain.RouteProblem
}

// converse begins the conversation. openvpn waits until it hears "hold release".
func converse(conn net.Conn, user, pass string) *talk {
	t := &talk{conn: conn, user: user, pass: pass, up: make(chan struct{}), over: make(chan struct{})}
	t.done.Go(t.listen)
	return t
}

func (t *talk) listen() {
	lines := bufio.NewScanner(t.conn)
	lines.Buffer(nil, maxLine)
	t.send("log on")
	t.send("state on")
	for lines.Scan() {
		kind, text, found := strings.Cut(strings.TrimRight(lines.Text(), "\r"), ":")
		if !found {
			continue
		}
		switch kind {
		case ">HOLD":
			t.hold(text)
		case ">PASSWORD":
			t.password(text)
		case ">STATE":
			t.state(strings.Split(text, ","))
		case ">LOG":
			t.log(text)
		}
	}
	t.end(domain.RouteVPNStopped)
}

// send writes one command.
func (t *talk) send(command string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	_ = t.conn.SetWriteDeadline(time.Now().Add(sendLimit))
	_, _ = t.conn.Write([]byte(command + "\n")) // a lost connection ends listen
}

// end notes why the tunnel cannot be used; the first reason counts.
func (t *talk) end(problem domain.RouteProblem) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.problem == "" {
		t.problem = problem
		close(t.over)
	}
}

// close ends the conversation, and with it openvpn if that still runs.
func (t *talk) close() {
	_ = t.conn.Close()
	t.done.Wait()
}

func (t *talk) isUp() bool {
	select {
	case <-t.up:
		return true
	default:
		return false
	}
}

// hold lets openvpn try a server, after the pause that it wants.
func (t *talk) hold(text string) {
	if t.isUp() {
		t.end(domain.RouteUnreachable) // it begins anew, and its device has gone
		return
	}
	t.mu.Lock()
	t.starts++
	t.mu.Unlock()
	seconds, _ := strconv.Atoi(text[strings.LastIndex(text, ":")+1:]) // none before version 2.5 of the notes
	pause := min(max(time.Duration(seconds)*time.Second, 0), longHold)
	if pause == 0 {
		t.send("hold release")
		return
	}
	time.AfterFunc(pause, func() { t.send("hold release") })
}

// password answers a question for a user name and a password.
func (t *talk) password(text string) {
	refused, failed := strings.CutPrefix(text, "Verification Failed: ")
	switch {
	case failed && strings.HasPrefix(refused, "'Private Key'"), strings.HasPrefix(text, "Need 'Private Key'"):
		t.end(domain.RouteKeyLocked)
	case failed:
		t.end(domain.RouteLoginRefused)
	case text == "Need 'Auth' username/password" && t.user != "":
		t.send(`username "Auth" ` + quote(t.user))
		t.send(`password "Auth" ` + quote(t.pass))
	case strings.HasPrefix(text, "Need "): // also a code that is valid only once
		t.end(domain.RouteLoginMissing)
	}
}

func quote(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}

// state follows the states of openvpn: time, name, description, address of the tunnel.
func (t *talk) state(fields []string) {
	if len(fields) < 3 {
		return
	}
	switch fields[1] {
	case "CONNECTED":
		var address netip.Addr
		if len(fields) > 3 {
			address, _ = netip.ParseAddr(fields[3])
		}
		t.connected(address)
	case "RECONNECTING":
		if t.isUp() {
			t.end(domain.RouteUnreachable)
			return
		}
		t.mu.Lock()
		t.greeted = fields[2] == "tls-error"
		t.mu.Unlock()
	case "EXITING":
		if t.isUp() {
			t.end(domain.RouteVPNStopped)
		}
	}
}

func (t *talk) connected(address netip.Addr) {
	if t.isUp() {
		if address != t.given() { // the server has changed its mind, and the device is not ready for it
			t.end(domain.RouteUnreachable)
		}
		return
	}
	t.mu.Lock()
	t.address = address
	t.mu.Unlock()
	close(t.up)
}

// log finds the DNS servers in the settings that the server pushed. openvpn tells them
// only there when it does not apply them.
func (t *talk) log(text string) {
	fields := strings.SplitN(text, ",", 3) // time, kind, text
	if len(fields) < 3 {
		return
	}
	pushed, found := strings.CutPrefix(fields[2], pushText)
	if !found {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for setting := range strings.SplitSeq(strings.TrimSuffix(pushed, "'"), ",") {
		for _, server := range nameServers(strings.Fields(setting)) {
			if !slices.Contains(t.dns, server) {
				t.dns = append(t.dns, server)
			}
		}
	}
}

func (t *talk) given() netip.Addr {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.address
}

func (t *talk) pushed() []netip.Addr {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.dns)
}

func (t *talk) attempts() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.starts
}

func (t *talk) reason() domain.RouteProblem {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.problem
}

// late says why there is no tunnel after all the time that was given.
func (t *talk) late() domain.RouteProblem {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.greeted {
		return domain.RouteVPNCertificate
	}
	return domain.RouteUnreachable
}
