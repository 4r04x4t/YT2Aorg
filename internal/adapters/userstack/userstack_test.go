package userstack

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var (
	here, there   = netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("10.0.0.2")
	here6, there6 = netip.MustParseAddr("fd00::1"), netip.MustParseAddr("fd00::2")
)

func newStack(t *testing.T, opts Options, addresses ...netip.Addr) *Stack {
	t.Helper()
	s, err := New(addresses, 1420, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// join carries the packets of one stack to another, as a tunnel does.
func join(from, to *Stack) {
	const offset = 16
	packets, sizes := [][]byte{make([]byte, 2000)}, []int{0}
	for {
		n, err := from.Read(packets, sizes, offset)
		if err != nil {
			return
		}
		if n == 1 {
			_, _ = to.Write([][]byte{packets[0][:offset+sizes[0]]}, offset)
		}
	}
}

func TestConnections(t *testing.T) {
	var sent atomic.Int64
	near := newStack(t, Options{OnSend: func() { sent.Add(1) }, Probe: 50 * time.Millisecond}, here, here6)
	far := newStack(t, Options{}, there, there6)
	go join(near, far)
	go join(far, near)
	for _, to := range []netip.Addr{there, there6} {
		listener, err := far.ListenTCP(netip.AddrPortFrom(to, 80))
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			visitor, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = io.Copy(visitor, visitor)
			_ = visitor.Close()
		}()
		conn, err := near.DialTCP(t.Context(), netip.AddrPortFrom(to, 80))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(conn, "hello")
		before := sent.Load()
		time.Sleep(300 * time.Millisecond)
		if sent.Load() < before+2 {
			t.Error("a silent connection sends no probes")
		}
		_ = conn.CloseWrite()
		if text, err := io.ReadAll(conn); err != nil || string(text) != "hello" {
			t.Errorf("%s: %q, %v", to, text, err)
		}
		if _, err := near.DialTCP(t.Context(), netip.AddrPortFrom(to, 81)); err == nil {
			t.Error("connected to a port where nobody is")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := near.DialTCP(ctx, netip.MustParseAddrPort("11.0.0.1:80")); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("nobody there: %v", err)
	}
}

func TestForeignPackets(t *testing.T) {
	s := newStack(t, Options{}, here)
	if _, err := s.Write([][]byte{{}, {0x99, 1, 2}}, 0); err == nil {
		t.Error("a packet of no known protocol was taken")
	}
	if n, err := s.Write([][]byte{{0x45, 1}, {0x60}}, 0); n != 2 || err != nil {
		t.Errorf("broken packets: %d, %v", n, err)
	}
	if _, err := New([]netip.Addr{here, here}, 1420, Options{}); err == nil {
		t.Error("the same address was taken twice")
	}
}

// TestCloseUnderLoad: the stack of the WireGuard project panics here.
func TestCloseUnderLoad(t *testing.T) {
	for range 100 {
		s := newStack(t, Options{}, here)
		go join(s, s)
		var wait sync.WaitGroup
		for range 10 {
			wait.Go(func() {
				conn, err := s.DialUDP(netip.AddrPortFrom(there, 9))
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				for range 200 {
					if _, err := conn.Write(make([]byte, 100)); err != nil {
						return
					}
				}
			})
		}
		time.Sleep(time.Millisecond)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		wait.Wait()
		if _, err := s.Read([][]byte{nil}, []int{0}, 0); !errors.Is(err, os.ErrClosed) {
			t.Errorf("read: %v", err)
		}
		if _, err := s.Write([][]byte{{0x45}}, 0); !errors.Is(err, os.ErrClosed) {
			t.Errorf("write: %v", err)
		}
		if _, err := s.DialTCP(t.Context(), netip.AddrPortFrom(there, 9)); !errors.Is(err, os.ErrClosed) {
			t.Errorf("connect: %v", err)
		}
	}
}
