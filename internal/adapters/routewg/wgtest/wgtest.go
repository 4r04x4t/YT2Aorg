// Package wgtest runs a WireGuard server for tests, inside the test and without rights.
// Behind it lies an Internet of its own with a DNS server and the sites that a test
// names. Their addresses exist only there, so whatever reaches a site came through the
// tunnel.
package wgtest

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/userstack"
)

// The addresses in the tunnel.
var (
	DNS4 = netip.MustParseAddr("10.9.0.1")
	DNS6 = netip.MustParseAddr("fd09::1")
	// Private is where the peer also answers: the network of the VPN itself.
	Private = netip.MustParseAddr("10.9.0.7")
)

const mtu = 1420

// Peer is a WireGuard server on this computer.
type Peer struct {
	// Sites maps a host and port to an address on this computer that answers for it.
	Sites map[string]string
	// From, when set, is the address of this computer from which the sites are asked.
	From string
	// Only4 and Only6 give the sites addresses of one family.
	Only4, Only6 bool
	// Names adds names that lead to a given address.
	Names map[string]netip.Addr

	key, client *ecdh.PrivateKey
	shared      [32]byte
	addresses   map[string][2]netip.Addr
	port        string

	mu     sync.Mutex
	device *device.Device
	asked  []string
	conns  map[net.Conn]bool
	silent bool
}

// Start runs the server until the test ends.
func (p *Peer) Start(t testing.TB) *Peer {
	t.Helper()
	var err error
	if p.key, err = ecdh.X25519().GenerateKey(rand.Reader); err != nil {
		t.Fatal(err)
	}
	if p.client, err = ecdh.X25519().GenerateKey(rand.Reader); err != nil {
		t.Fatal(err)
	}
	_, _ = rand.Read(p.shared[:])
	p.addresses, p.conns, p.port = map[string][2]netip.Addr{}, map[net.Conn]bool{}, "0"
	hosts := make([]string, 0, len(p.Sites))
	for target := range p.Sites {
		host, _, _ := net.SplitHostPort(target)
		if !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	slices.Sort(hosts)
	for i, host := range hosts {
		p.addresses[host] = [2]netip.Addr{
			netip.AddrFrom4([4]byte{11, 22, 33, byte(i + 1)}), netip.MustParseAddr("2a00:11:22::" + strconv.FormatInt(int64(i+1), 16)),
		}
	}
	if err := p.Return(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	return p
}

// Return lets the server run again at its old port after Stop.
func (p *Peer) Return() error {
	addresses := []netip.Addr{DNS4, DNS6, Private}
	for _, pair := range p.addresses {
		addresses = append(addresses, pair[0], pair[1])
	}
	network, err := userstack.New(addresses, mtu, userstack.Options{})
	if err != nil {
		return err
	}
	// Wrapped, because the library would open a netlink socket for its own kind of socket.
	server := device.NewDevice(network, struct{ conn.Bind }{conn.NewDefaultBind()}, &device.Logger{Verbosef: device.DiscardLogf, Errorf: device.DiscardLogf})
	if err := server.IpcSet(strings.Join([]string{
		"private_key=" + hex.EncodeToString(p.key.Bytes()), "listen_port=" + p.port,
		"public_key=" + hex.EncodeToString(p.client.PublicKey().Bytes()), "preshared_key=" + hex.EncodeToString(p.shared[:]),
		"allowed_ip=10.9.0.2/32", "allowed_ip=fd09::2/128", "",
	}, "\n")); err != nil {
		return err
	}
	if err := server.Up(); err != nil {
		return err
	}
	p.mu.Lock()
	p.device = server
	p.port = p.read("listen_port")
	p.mu.Unlock()
	return p.serve(network)
}

func (p *Peer) serve(network *userstack.Stack) error {
	for _, at := range []netip.Addr{DNS4, DNS6} {
		questions, err := network.ListenUDP(netip.AddrPortFrom(at, 53))
		if err != nil {
			return err
		}
		go p.answerNames(questions)
	}
	listen := func(at netip.Addr, port, site string) error {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return err
		}
		listener, err := network.ListenTCP(netip.AddrPortFrom(at, uint16(number)))
		if err != nil {
			return err
		}
		go func() {
			for {
				visitor, err := listener.Accept()
				if err != nil {
					return
				}
				go p.join(visitor, site)
			}
		}()
		return nil
	}
	for target, site := range p.Sites {
		host, port, _ := net.SplitHostPort(target)
		for _, at := range p.addresses[host] {
			if err := listen(at, port, site); err != nil {
				return err
			}
		}
		if err := listen(Private, port, site); err != nil && !strings.Contains(err.Error(), "in use") {
			return err
		}
	}
	return nil
}

func (p *Peer) answerNames(questions net.PacketConn) {
	packet := make([]byte, 1500)
	for {
		n, from, err := questions.ReadFrom(packet)
		if err != nil {
			return
		}
		var message dnsmessage.Message
		if message.Unpack(packet[:n]) != nil || len(message.Questions) != 1 {
			continue
		}
		p.mu.Lock()
		silent := p.silent
		p.mu.Unlock()
		if silent {
			continue
		}
		p.answer(&message)
		if answer, err := message.Pack(); err == nil {
			_, _ = questions.WriteTo(answer, from)
		}
	}
}

func (p *Peer) answer(message *dnsmessage.Message) {
	question := message.Questions[0]
	name := strings.TrimSuffix(strings.ToLower(question.Name.String()), ".")
	p.mu.Lock()
	p.asked = append(p.asked, name)
	p.mu.Unlock()
	message.Response, message.RecursionAvailable = true, true
	pair, known := p.addresses[name]
	if address, given := p.Names[name]; given {
		pair, known = [2]netip.Addr{address, netip.IPv6Loopback()}, true
	}
	header := dnsmessage.ResourceHeader{Name: question.Name, Class: dnsmessage.ClassINET, TTL: 60}
	switch {
	case !known:
		message.RCode = dnsmessage.RCodeNameError
	case question.Type == dnsmessage.TypeA && !p.Only6:
		message.Answers = []dnsmessage.Resource{{Header: header, Body: &dnsmessage.AResource{A: pair[0].As4()}}}
	case question.Type == dnsmessage.TypeAAAA && !p.Only4:
		message.Answers = []dnsmessage.Resource{{Header: header, Body: &dnsmessage.AAAAResource{AAAA: pair[1].As16()}}}
	}
}

// join connects a visitor with the site on this computer.
func (p *Peer) join(visitor net.Conn, site string) {
	defer func() { _ = visitor.Close() }()
	dialer := &net.Dialer{}
	if p.From != "" {
		dialer.LocalAddr = &net.TCPAddr{IP: net.ParseIP(p.From)}
	}
	there, err := dialer.Dial("tcp", site) //nolint:noctx // a test
	if err != nil {
		return
	}
	defer func() { _ = there.Close() }()
	p.mu.Lock()
	if p.device == nil {
		p.mu.Unlock()
		return
	}
	p.conns[there] = true
	p.mu.Unlock()
	go func() {
		_, _ = io.Copy(there, visitor)
		_ = there.(*net.TCPConn).CloseWrite()
	}()
	_, _ = io.Copy(visitor, there)
}

// Stop lets the server vanish without a word, as a computer that loses its power.
func (p *Peer) Stop() {
	p.mu.Lock()
	server := p.device
	p.device = nil
	for there := range p.conns {
		_ = there.Close()
		delete(p.conns, there)
	}
	p.mu.Unlock()
	if server != nil {
		server.Close()
	}
}

// Silence lets the DNS server answer nothing, or answer again.
func (p *Peer) Silence(silent bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.silent = silent
}

// Asked returns the names that were looked up in the tunnel.
func (p *Peer) Asked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asked)
}

// Received returns how many bytes came from the client.
func (p *Peer) Received() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.device == nil {
		return 0
	}
	bytes, _ := strconv.Atoi(p.read("rx_bytes"))
	return bytes
}

// read returns a value of the device. p.mu must be held.
func (p *Peer) read(name string) string {
	text, _ := p.device.IpcGet()
	for line := range strings.SplitSeq(text, "\n") {
		if value, found := strings.CutPrefix(line, name+"="); found {
			return value
		}
	}
	return "0"
}

// Endpoint returns the host and port of the server.
func (p *Peer) Endpoint() string { return "127.0.0.1:" + p.port }

// Secrets returns the keys in the file.
func (p *Peer) Secrets() []string {
	return []string{text(p.client.Bytes()), text(p.shared[:]), hex.EncodeToString(p.client.Bytes()), hex.EncodeToString(p.shared[:])}
}

// File returns the wg-quick file of the client, with a command that must never run: it
// would create the file witness.
func (p *Peer) File(witness string) string {
	return fmt.Sprintf(`# made by a test
[Interface]
PrivateKey = %s
Address = 10.9.0.2/32, fd09::2/128
DNS = %s, %s, example.lan
PostUp = touch %s; iptables -F
PostDown = touch %s
Table = off

[Peer]
PublicKey = %s
PresharedKey = %s
AllowedIPs = 0.0.0.0/0, ::/0
Endpoint = %s
`, text(p.client.Bytes()), DNS4, DNS6, witness, witness, text(p.key.PublicKey().Bytes()), text(p.shared[:]), p.Endpoint())
}

func text(key []byte) string { return base64.StdEncoding.EncodeToString(key) }
