package web

import (
	"context"
	"crypto/tls"
	"net"
	"net/netip"
	"sync"
)

const (
	maxConnections = 256
	// maxConnectionsPerAddress keeps one stranger from using up all of them.
	maxConnectionsPerAddress = 32
)

// limitedListener bounds the open connections. When there are too many, a new
// one takes the place of the oldest on which nobody is logged in, so that
// connections that only wait lock nobody out. An address that has too many of
// its own is refused.
type limitedListener struct {
	net.Listener
	// perAddress returns the limit of one address; nil means no such limit.
	perAddress func(netip.Addr) int
	places     chan struct{}
	closed     chan struct{}
	once       sync.Once

	mu   sync.Mutex
	open map[netip.Addr]int
	// strangers are the connections without a login, with their number.
	strangers map[*limitedConn]uint64
	accepted  uint64
}

func newLimitedListener(listener net.Listener, perAddress func(netip.Addr) int) *limitedListener {
	return &limitedListener{
		Listener: listener, perAddress: perAddress, places: make(chan struct{}, maxConnections),
		closed: make(chan struct{}), open: make(map[netip.Addr]int), strangers: make(map[*limitedConn]uint64),
	}
}

// Accept implements net.Listener.
func (l *limitedListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if !l.take() {
			_ = conn.Close()
			return nil, net.ErrClosed
		}
		limited := &limitedConn{Conn: conn, listener: l, address: remoteAddress(conn.RemoteAddr().String())}
		if l.enter(limited) {
			return limited, nil
		}
		_ = conn.Close()
		<-l.places
	}
}

// take waits for a place; it is false when the listener is closed.
func (l *limitedListener) take() bool {
	select {
	case l.places <- struct{}{}:
		return true
	default:
	}
	if oldest := l.oldestStranger(); oldest != nil {
		_ = oldest.Close()
	}
	select {
	case l.places <- struct{}{}:
		return true
	case <-l.closed:
		return false
	}
}

func (l *limitedListener) oldestStranger() *limitedConn {
	l.mu.Lock()
	defer l.mu.Unlock()
	var oldest *limitedConn
	for conn, number := range l.strangers {
		if oldest == nil || number < l.strangers[oldest] {
			oldest = conn
		}
	}
	return oldest
}

// Close implements net.Listener.
func (l *limitedListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return l.Listener.Close()
}

func (l *limitedListener) enter(conn *limitedConn) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.perAddress != nil && l.open[conn.address] >= l.perAddress(conn.address) {
		return false
	}
	l.open[conn.address]++
	l.accepted++
	l.strangers[conn] = l.accepted
	return true
}

func (l *limitedListener) leave(conn *limitedConn) {
	l.mu.Lock()
	if l.open[conn.address]--; l.open[conn.address] <= 0 {
		delete(l.open, conn.address)
	}
	delete(l.strangers, conn)
	l.mu.Unlock()
	<-l.places
}

type limitedConn struct {
	net.Conn
	listener *limitedListener
	address  netip.Addr
	once     sync.Once
}

// Close implements net.Conn.
func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.listener.leave(c) })
	return err
}

// loggedIn keeps the connection from being closed for another one.
func (c *limitedConn) loggedIn() {
	c.listener.mu.Lock()
	defer c.listener.mu.Unlock()
	delete(c.listener.strangers, c)
}

type connKey struct{}

// withConn lets a request find its connection.
func withConn(ctx context.Context, conn net.Conn) context.Context {
	if encrypted, ok := conn.(*tls.Conn); ok {
		conn = encrypted.NetConn()
	}
	return context.WithValue(ctx, connKey{}, conn)
}

// keepConn protects the connection of a request that comes from a logged-in
// browser.
func keepConn(ctx context.Context) {
	if conn, ok := ctx.Value(connKey{}).(*limitedConn); ok {
		conn.loggedIn()
	}
}

// remoteAddress reads the address out of host:port; it is the zero Addr when
// there is none.
func remoteAddress(hostPort string) netip.Addr {
	address, err := netip.ParseAddrPort(hostPort)
	if err != nil {
		return netip.Addr{}
	}
	return address.Addr().Unmap().WithZone("")
}
