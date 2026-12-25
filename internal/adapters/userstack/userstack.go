// Package userstack is a network of its own inside the program: a TCP/IP stack without a
// device, rights or any change to the computer. A WireGuard tunnel carries its packets
// (ADR-0023).
//
// The WireGuard project has such a stack, too (tun/netstack). It panics when it is closed
// while something is still sent, which would end the whole server together with one tunnel.
package userstack

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

const (
	nic = 1
	// queued is how many packets may wait for the tunnel. TCP sends a lost one again.
	queued = 1024
)

// Stack is a tun.Device whose other end is a TCP/IP stack.
type Stack struct {
	link   *channel.Endpoint
	stack  *stack.Stack
	mtu    int
	opts   Options
	events chan tun.Event
	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
}

var _ tun.Device = (*Stack)(nil)

// Options of a stack.
type Options struct {
	// OnSend, when set, is called for every packet that leaves; it must not block.
	OnSend func()
	// Probe, when set, is how long a connection may be silent before TCP asks whether the
	// other side is still there.
	Probe time.Duration
}

// New returns a stack that has the addresses.
func New(addresses []netip.Addr, mtu int, opts Options) (*Stack, error) {
	s := &Stack{
		link: channel.New(queued, uint32(mtu), ""), mtu: mtu, opts: opts, events: make(chan tun.Event, 1), // #nosec G115 -- the caller checks it
		stack: stack.New(stack.Options{
			NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
			TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
			HandleLocal:        true,
		}),
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	if err := s.configure(addresses); err != nil {
		_ = s.Close()
		return nil, err
	}
	s.events <- tun.EventUp
	return s, nil
}

func (s *Stack) configure(addresses []netip.Addr) error {
	// Both are off by default. Without them a distant site is slow.
	selective, growing := tcpip.TCPSACKEnabled(true), tcpip.TCPModerateReceiveBufferOption(true)
	if err := s.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &selective); err != nil {
		return errors.New(err.String())
	}
	if err := s.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &growing); err != nil {
		return errors.New(err.String())
	}
	if err := s.stack.CreateNIC(nic, s.link); err != nil {
		return errors.New(err.String())
	}
	for _, address := range addresses {
		address = address.Unmap()
		full := tcpip.ProtocolAddress{Protocol: protocolOf(address), AddressWithPrefix: tcpip.AddrFromSlice(address.AsSlice()).WithPrefix()}
		if err := s.stack.AddProtocolAddress(nic, full, stack.AddressProperties{}); err != nil {
			return fmt.Errorf("an address of the tunnel: %s", err)
		}
		network := header.IPv4EmptySubnet
		if address.Is6() {
			network = header.IPv6EmptySubnet
		}
		s.stack.AddRoute(tcpip.Route{Destination: network, NIC: nic})
	}
	return nil
}

func protocolOf(address netip.Addr) tcpip.NetworkProtocolNumber {
	if address.Is4() {
		return ipv4.ProtocolNumber
	}
	return ipv6.ProtocolNumber
}

func place(address netip.AddrPort) (tcpip.FullAddress, tcpip.NetworkProtocolNumber) {
	host := address.Addr().Unmap()
	return tcpip.FullAddress{NIC: nic, Addr: tcpip.AddrFromSlice(host.AsSlice()), Port: address.Port()}, protocolOf(host)
}

// DialTCP connects to an address on the other side of the tunnel. The function of gonet
// does not let its callers switch on the probes.
func (s *Stack) DialTCP(ctx context.Context, address netip.AddrPort) (*gonet.TCPConn, error) {
	if s.ctx.Err() != nil {
		return nil, os.ErrClosed
	}
	to, protocol := place(address)
	var queue waiter.Queue
	end, failure := s.stack.NewEndpoint(tcp.ProtocolNumber, protocol, &queue)
	if failure != nil {
		return nil, errors.New(failure.String())
	}
	if s.opts.Probe > 0 {
		idle, interval := tcpip.KeepaliveIdleOption(s.opts.Probe), tcpip.KeepaliveIntervalOption(s.opts.Probe)
		if failure := cmp.Or(end.SetSockOpt(&idle), end.SetSockOpt(&interval)); failure != nil {
			end.Close()
			return nil, errors.New(failure.String())
		}
		end.SocketOptions().SetKeepAlive(true)
	}
	entry, connected := waiter.NewChannelEntry(waiter.WritableEvents)
	queue.EventRegister(&entry)
	defer queue.EventUnregister(&entry)
	failure = end.Connect(to)
	if _, started := failure.(*tcpip.ErrConnectStarted); started {
		select {
		case <-ctx.Done():
			end.Close()
			return nil, ctx.Err()
		case <-connected:
			failure = end.LastError()
		}
	}
	if failure != nil {
		end.Close()
		return nil, errors.New(failure.String())
	}
	return gonet.NewTCPConn(&queue, end), nil
}

// DialUDP returns a socket that exchanges packets with one address.
func (s *Stack) DialUDP(address netip.AddrPort) (*gonet.UDPConn, error) {
	if s.ctx.Err() != nil {
		return nil, os.ErrClosed
	}
	to, protocol := place(address)
	return gonet.DialUDP(s.stack, nil, &to, protocol)
}

// ListenTCP accepts connections from the tunnel. Only tests do that.
func (s *Stack) ListenTCP(address netip.AddrPort) (*gonet.TCPListener, error) {
	at, protocol := place(address)
	return gonet.ListenTCP(s.stack, at, protocol)
}

// ListenUDP receives packets from the tunnel. Only tests do that.
func (s *Stack) ListenUDP(address netip.AddrPort) (*gonet.UDPConn, error) {
	at, protocol := place(address)
	return gonet.DialUDP(s.stack, &at, nil, protocol)
}

// Read implements tun.Device: it waits for the next packet that the stack sends.
func (s *Stack) Read(buffers [][]byte, sizes []int, offset int) (int, error) {
	packet := s.link.ReadContext(s.ctx)
	if packet == nil {
		return 0, os.ErrClosed
	}
	defer packet.DecRef()
	view := packet.ToView()
	defer view.Release()
	sizes[0] = copy(buffers[0][offset:], view.AsSlice())
	if s.opts.OnSend != nil {
		s.opts.OnSend()
	}
	return 1, nil
}

// Write implements tun.Device: it hands packets of the tunnel to the stack.
func (s *Stack) Write(packets [][]byte, offset int) (int, error) {
	if s.ctx.Err() != nil {
		return 0, os.ErrClosed
	}
	for i, packet := range packets {
		if packet = packet[offset:]; len(packet) == 0 {
			continue
		}
		protocol := header.IPv4ProtocolNumber
		switch packet[0] >> 4 {
		case 4:
		case 6:
			protocol = header.IPv6ProtocolNumber
		default:
			return i, syscall.EAFNOSUPPORT
		}
		received := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(packet)})
		s.link.InjectInbound(protocol, received)
		received.DecRef()
	}
	return len(packets), nil
}

// Close ends every connection and waits until nothing of the stack runs any more.
func (s *Stack) Close() error {
	s.once.Do(func() {
		s.cancel()
		s.link.Close()
		s.stack.Destroy()
		close(s.events)
	})
	return nil
}

// File implements tun.Device; there is none.
func (s *Stack) File() *os.File { return nil }

// MTU implements tun.Device.
func (s *Stack) MTU() (int, error) { return s.mtu, nil }

// Name implements tun.Device.
func (s *Stack) Name() (string, error) { return "userstack", nil }

// Events implements tun.Device.
func (s *Stack) Events() <-chan tun.Event { return s.events }

// BatchSize implements tun.Device.
func (s *Stack) BatchSize() int { return 1 }
