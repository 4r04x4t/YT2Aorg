package tunneldns

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

var (
	good = netip.MustParseAddr("10.0.0.1")
	bad  = netip.MustParseAddr("10.0.0.2")
	site = netip.MustParseAddr("11.22.33.44")
)

// server answers in memory; answer returns nil to say nothing.
type server struct {
	asked  atomic.Int64
	answer func(server netip.Addr, network string, query dnsmessage.Message) []byte
}

func (s *server) dial(_ context.Context, network string, address netip.AddrPort) (net.Conn, error) {
	if address.Port() != 53 {
		return nil, errors.New("not the port of DNS")
	}
	near, far := net.Pipe()
	go func() {
		defer func() { _ = far.Close() }()
		packet := make([]byte, 1024)
		if network == "tcp" {
			_, _ = io.ReadFull(far, packet[:2])
		}
		n, err := far.Read(packet)
		var query dnsmessage.Message
		if err != nil || query.Unpack(packet[:n]) != nil {
			return
		}
		s.asked.Add(1)
		answer := s.answer(address.Addr(), network, query)
		if answer == nil {
			_, _ = io.Copy(io.Discard, far) // until the other side gives up
			return
		}
		if network == "tcp" {
			answer = append(binary.BigEndian.AppendUint16(nil, uint16(len(answer))), answer...) // #nosec G115 -- a test
		}
		_, _ = far.Write(answer)
	}()
	return near, nil
}

func reply(t *testing.T, query dnsmessage.Message, change func(*dnsmessage.Message)) []byte {
	t.Helper()
	query.Response = true
	header := dnsmessage.ResourceHeader{Name: query.Questions[0].Name, Class: dnsmessage.ClassINET}
	query.Answers = []dnsmessage.Resource{
		{Header: header, Body: &dnsmessage.CNAMEResource{CNAME: dnsmessage.MustNewName("other.test.")}},
		{Header: header, Body: &dnsmessage.AResource{A: site.As4()}},
		{Header: header, Body: &dnsmessage.AAAAResource{AAAA: netip.MustParseAddr("2a00::1").As16()}},
	}
	if change != nil {
		change(&query)
	}
	packed, err := query.Pack()
	if err != nil {
		t.Error(err)
	}
	return packed
}

func TestLookup(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*dnsmessage.Message)
		six    bool
		want   string
		err    error
	}{
		"address":      {nil, false, "11.22.33.44", nil},
		"IPv6":         {nil, true, "2a00::1", nil},
		"no such name": {func(m *dnsmessage.Message) { m.RCode, m.Answers = dnsmessage.RCodeNameError, nil }, false, "", ErrNoAddress},
		"no address":   {func(m *dnsmessage.Message) { m.Answers = m.Answers[:1] }, false, "", ErrNoAddress},
		"refused":      {func(m *dnsmessage.Message) { m.RCode, m.Answers = dnsmessage.RCodeRefused, nil }, false, "", ErrSilent},
	} {
		t.Run(name, func(t *testing.T) {
			s := &server{answer: func(_ netip.Addr, _ string, query dnsmessage.Message) []byte { return reply(t, query, tt.change) }}
			r := Resolver{Servers: []netip.Addr{good}, Dial: s.dial}
			found, err := r.Lookup(t.Context(), "media.test", tt.six)
			if !errors.Is(err, tt.err) || tt.want != "" && !slices.Equal(found, []netip.Addr{netip.MustParseAddr(tt.want)}) {
				t.Errorf("%v, %v", found, err)
			}
		})
	}
}

func TestLongAnswersComeOverTCP(t *testing.T) {
	var networks []string
	s := &server{}
	s.answer = func(_ netip.Addr, network string, query dnsmessage.Message) []byte {
		networks = append(networks, network)
		return reply(t, query, func(m *dnsmessage.Message) { m.Truncated = network == "udp" })
	}
	r := Resolver{Servers: []netip.Addr{good}, Dial: s.dial}
	if found, err := r.Lookup(t.Context(), "media.test.", false); err != nil || len(found) != 1 || !slices.Equal(networks, []string{"udp", "tcp"}) {
		t.Errorf("%v, %v over %v", found, err, networks)
	}
}

// TestAnotherServerHelps: a dead one costs its time once and not for every name.
func TestAnotherServerHelps(t *testing.T) {
	s := &server{}
	s.answer = func(at netip.Addr, _ string, query dnsmessage.Message) []byte {
		if at == bad {
			return reply(t, query, func(m *dnsmessage.Message) { m.RCode = dnsmessage.RCodeServerFailure })
		}
		return reply(t, query, nil)
	}
	r := Resolver{Servers: []netip.Addr{bad, good}, Dial: s.dial}
	for range 3 {
		if _, err := r.Lookup(t.Context(), "media.test", false); err != nil {
			t.Fatal(err)
		}
	}
	if asked := s.asked.Load(); asked != 4 {
		t.Errorf("asked %d times, want 4", asked)
	}
}

func TestForeignAnswersDoNotCount(t *testing.T) {
	for name, change := range map[string]func(*dnsmessage.Message){
		"another number":   func(m *dnsmessage.Message) { m.ID++ },
		"another question": func(m *dnsmessage.Message) { m.Questions[0].Name = dnsmessage.MustNewName("evil.test.") },
		"a question":       func(m *dnsmessage.Message) { m.Response = false },
	} {
		s := &server{answer: func(_ netip.Addr, _ string, query dnsmessage.Message) []byte { return reply(t, query, change) }}
		r := Resolver{Servers: []netip.Addr{good}, Dial: s.dial}
		if found, err := r.Lookup(t.Context(), "media.test", false); !errors.Is(err, ErrSilent) {
			t.Errorf("%s: %v, %v", name, found, err)
		}
	}
}

func TestLookupStops(t *testing.T) {
	s := &server{answer: func(netip.Addr, string, dnsmessage.Message) []byte { return nil }}
	r := Resolver{Servers: []netip.Addr{good}, Dial: s.dial}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	began := time.Now()
	if _, err := r.Lookup(ctx, "media.test", false); !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > 2*time.Second {
		t.Errorf("%v after %s", err, time.Since(began))
	}
	for _, name := range []string{strings.Repeat("a", 300), strings.Repeat("a", 64) + ".test", "a..test"} {
		if _, err := r.Lookup(t.Context(), name, false); !errors.Is(err, ErrNoAddress) {
			t.Errorf("%.10s: %v", name, err)
		}
	}
}
