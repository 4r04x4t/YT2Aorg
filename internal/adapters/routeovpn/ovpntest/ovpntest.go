//go:build linux

// Package ovpntest runs a real OpenVPN server for tests, in a network namespace of its
// own. Behind it lies an Internet with a DNS server and the sites that a test names. Their
// addresses exist only there, so whatever reaches a site came through the tunnel. The test
// itself has to run in a user namespace with the right to make others.
package ovpntest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/tunneldns/dnstest"
)

// DNS is the DNS server that the VPN server pushes. It is not in its own network.
const DNS = "10.9.0.53"

const inside = "127.0.0.1:1194"

// Peer is an OpenVPN server on this computer.
type Peer struct {
	// Sites maps a host and port to an address on this computer that answers for it.
	Sites map[string]string
	// From, when set, is the address of this computer from which the sites are asked.
	From string
	// Push are more settings that the server sends to its clients.
	Push []string
	// Network is that of the VPN, 10.8.0.0/24 when it is not set.
	Network netip.Prefix

	// User and Password are the login of the client.
	User, Password string

	names  *dnstest.Server
	ca     string
	shared string
	port   int
	jobs   chan func()

	mu    sync.Mutex
	gone  bool
	conns map[net.Conn]bool
	ways  map[string]*net.UDPConn // to the server, by the address of a client
}

// Available returns why there cannot be a server here, or "".
func Available() string {
	if _, err := exec.LookPath("openvpn"); err != nil {
		return "openvpn is not installed"
	}
	if tun, err := os.OpenFile("/dev/net/tun", os.O_RDWR, 0); err != nil {
		return "there is no /dev/net/tun"
	} else if err := tun.Close(); err != nil {
		return err.Error()
	}
	return ""
}

// Start runs the server until the test ends.
func (p *Peer) Start(t testing.TB) *Peer {
	t.Helper()
	p.User, p.Password = "somebody", `pa"ss\word-marker`
	p.conns, p.ways, p.jobs = map[net.Conn]bool{}, map[string]*net.UDPConn{}, make(chan func())
	if !p.Network.IsValid() {
		p.Network = netip.MustParsePrefix("10.8.0.0/24")
	}
	p.names = &dnstest.Server{Hosts: map[string]netip.Addr{}}
	hosts := make([]string, 0, len(p.Sites))
	for target := range p.Sites {
		host, _, _ := net.SplitHostPort(target)
		hosts = append(hosts, host)
	}
	slices.Sort(hosts)
	addresses := []string{DNS + "/32"}
	for i, host := range slices.Compact(hosts) {
		p.names.Hosts[host] = netip.AddrFrom4([4]byte{11, 22, 33, byte(i + 1)})
		addresses = append(addresses, p.names.Hosts[host].String()+"/32")
	}
	ready := make(chan error)
	go p.live(ready)
	if err := <-ready; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { close(p.jobs) })
	p.do(t, func() error { return Loopback(addresses...) })
	p.do(t, func() error { return p.serveSites(t) })
	p.do(t, func() error { return p.run(t) })
	outside, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = outside.Close() })
	p.port = outside.LocalAddr().(*net.UDPAddr).Port
	go p.relay(outside)
	return p
}

// live runs what is given to it on a thread in another network. Sockets stay in the
// network in which they were made, whoever uses them.
func (p *Peer) live(ready chan<- error) {
	runtime.LockOSThread() // never unlocked: the thread ends with this goroutine
	if unix.Gettid() == unix.Getpid() {
		// /proc/self/net shows the network of the first thread, so that one stays here.
		done := make(chan struct{})
		go func() {
			defer close(done)
			p.live(ready)
		}()
		<-done
		return
	}
	ready <- unix.Unshare(unix.CLONE_NEWNET)
	for job := range p.jobs {
		job()
	}
}

func (p *Peer) do(t testing.TB, job func() error) {
	t.Helper()
	done := make(chan error)
	p.jobs <- func() { done <- job() }
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Loopback brings up the loopback interface with more addresses, such as 192.0.2.1/32.
func Loopback(addresses ...string) error {
	socket, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(socket) }()
	up, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	up.SetUint16(unix.IFF_UP | unix.IFF_RUNNING)
	if err := unix.IoctlIfreq(socket, unix.SIOCSIFFLAGS, up); err != nil {
		return err
	}
	for i, address := range addresses {
		extra, err := unix.NewIfreq("lo:" + strconv.Itoa(i+1))
		if err != nil {
			return err
		}
		prefix := netip.MustParsePrefix(address)
		for _, change := range []struct {
			request uint
			value   []byte
		}{{unix.SIOCSIFADDR, prefix.Addr().AsSlice()}, {unix.SIOCSIFNETMASK, net.CIDRMask(prefix.Bits(), 32)}} {
			if err := errors.Join(extra.SetInet4Addr(change.value), unix.IoctlIfreq(socket, change.request, extra)); err != nil {
				return fmt.Errorf("add %s: %w", address, err)
			}
		}
	}
	return nil
}

func (p *Peer) serveSites(t testing.TB) error {
	questions, err := net.ListenPacket("udp", DNS+":53") //nolint:noctx // a test
	if err != nil {
		return err
	}
	t.Cleanup(func() { _ = questions.Close() })
	go p.names.Serve(questions)
	for target, site := range p.Sites {
		host, port, _ := net.SplitHostPort(target)
		listener, err := net.Listen("tcp", net.JoinHostPort(p.names.Hosts[host].String(), port)) //nolint:noctx // a test
		if err != nil {
			return err
		}
		t.Cleanup(func() { _ = listener.Close() })
		go func() {
			for {
				visitor, err := listener.Accept()
				if err != nil {
					return
				}
				go p.join(visitor, site)
			}
		}()
	}
	return nil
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
	if p.gone {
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

// run starts openvpn as a server.
func (p *Peer) run(t testing.TB) error {
	folder := t.TempDir()
	server, err := p.makeKeys()
	if err != nil {
		return err
	}
	check := filepath.Join(folder, "check")
	login := filepath.Join(folder, "login")
	// The password is compared as a file, so that no shell reads it.
	if err := errors.Join(
		os.WriteFile(login, []byte(p.User+"\n"+p.Password+"\n"), 0o600),
		os.WriteFile(check, []byte("#!/bin/sh\nexec cmp -s \"$1\" "+login+"\n"), 0o700), // #nosec G306 -- a script of the test
	); err != nil {
		return err
	}
	lines := []string{
		"server " + p.Network.Addr().String() + " 255.255.255.0", "topology subnet", "dev tun9", "proto udp", "local 127.0.0.1", "port 1194",
		"dh none", "duplicate-cn", "verify-client-cert none", "username-as-common-name", "keepalive 1 6", "script-security 2",
		"auth-user-pass-verify " + check + " via-file", "tmp-dir " + folder, "verb 3", "disable-dco", server,
		`push "dhcp-option DNS ` + DNS + `"`,
	}
	for _, push := range p.Push {
		lines = append(lines, `push "`+push+`"`)
	}
	file := filepath.Join(folder, "server.conf")
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	log, err := os.Create(filepath.Join(folder, "log")) // #nosec G304 -- in the folder of the test
	if err != nil {
		return err
	}
	cmd := exec.Command("openvpn", "--config", file) // #nosec G204 -- fixed name
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{AmbientCaps: []uintptr{unix.CAP_NET_ADMIN}, Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return err
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = log.Close()
		if text, err := os.ReadFile(log.Name()); err == nil && t.Failed() {
			t.Logf("the OpenVPN server:\n%s", text)
		}
	})
	for range 500 {
		if text, _ := os.ReadFile(log.Name()); strings.Contains(string(text), "Initialization Sequence Completed") {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	text, _ := os.ReadFile(log.Name())
	return fmt.Errorf("the OpenVPN server does not start:\n%s", text)
}

// relay carries packets between the clients here and the server in its own network.
func (p *Peer) relay(outside *net.UDPConn) {
	packet := make([]byte, 65536)
	for {
		n, from, err := outside.ReadFromUDPAddrPort(packet)
		if err != nil {
			return
		}
		p.mu.Lock()
		gone, way := p.gone, p.ways[from.String()]
		p.mu.Unlock()
		if gone {
			continue
		}
		if way == nil {
			made := make(chan *net.UDPConn)
			p.jobs <- func() {
				to := net.UDPAddrFromAddrPort(netip.MustParseAddrPort(inside))
				conn, _ := net.DialUDP("udp", nil, to)
				made <- conn
			}
			if way = <-made; way == nil {
				continue
			}
			p.mu.Lock()
			p.ways[from.String()] = way
			p.mu.Unlock()
			go p.back(outside, way, from)
		}
		_, _ = way.Write(packet[:n])
	}
}

func (p *Peer) back(outside, way *net.UDPConn, to netip.AddrPort) {
	defer func() { _ = way.Close() }()
	packet := make([]byte, 65536)
	for {
		n, err := way.Read(packet)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		p.mu.Lock()
		gone := p.gone
		p.mu.Unlock()
		if err != nil || gone {
			time.Sleep(time.Millisecond)
			continue
		}
		if _, err := outside.WriteToUDPAddrPort(packet[:n], to); errors.Is(err, net.ErrClosed) {
			return
		}
	}
}

// Stop lets the server vanish without a word, as a computer that loses its power.
func (p *Peer) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gone = true
	for there := range p.conns {
		_ = there.Close()
		delete(p.conns, there)
	}
}

// Return lets the server be reached again after Stop.
func (p *Peer) Return() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gone = false
}

// Asked returns the names that were looked up in the tunnel.
func (p *Peer) Asked() []string { return p.names.Asked() }

// Endpoint returns the host and port of the server.
func (p *Peer) Endpoint() string { return "127.0.0.1:" + strconv.Itoa(p.port) }

// Secrets returns what must be seen nowhere.
func (p *Peer) Secrets() []string {
	return []string{p.Password, strings.Split(p.shared, "\n")[3]}
}

// Profile returns the file for a client.
func (p *Peer) Profile() string {
	host, port, _ := net.SplitHostPort(p.Endpoint())
	return "# made by a test\nclient\ndev tun\nproto udp\nremote " + host + " " + port + "\nnobind\npersist-tun\nremote-cert-tls server\n" +
		"redirect-gateway def1\nauth-user-pass\n<ca>\n" + p.ca + "</ca>\n<tls-crypt>\n" + p.shared + "</tls-crypt>\n"
}

// makeKeys returns the part of the server's file with its keys.
func (p *Peer) makeKeys() (string, error) {
	random := make([]byte, 256)
	_, _ = rand.Read(random)
	var shared strings.Builder
	shared.WriteString("-----BEGIN OpenVPN Static key V1-----\n")
	for line := range slices.Chunk(random, 16) {
		shared.WriteString(hex.EncodeToString(line) + "\n")
	}
	shared.WriteString("-----END OpenVPN Static key V1-----\n")
	p.shared = shared.String()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	authority := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test authority"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	server := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "test server"}, NotBefore: authority.NotBefore, NotAfter: authority.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	signedCA, err := x509.CreateCertificate(rand.Reader, authority, authority, &caKey.PublicKey, caKey)
	if err != nil {
		return "", err
	}
	signed, err := x509.CreateCertificate(rand.Reader, server, authority, &key.PublicKey, caKey)
	if err != nil {
		return "", err
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	block := func(kind string, raw []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: raw}))
	}
	p.ca = block("CERTIFICATE", signedCA)
	return "<ca>\n" + p.ca + "</ca>\n<cert>\n" + block("CERTIFICATE", signed) + "</cert>\n<key>\n" + block("PRIVATE KEY", private) +
		"</key>\n<tls-crypt>\n" + p.shared + "</tls-crypt>", nil
}
