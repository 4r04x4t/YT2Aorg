// Package dnstest is a small DNS server for tests of tunnels.
package dnstest

import (
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"golang.org/x/net/dns/dnsmessage"
)

// Server answers questions for IPv4 addresses.
type Server struct {
	// Hosts are the names that it knows. No other one exists.
	Hosts map[string]netip.Addr

	mu     sync.Mutex
	asked  []string
	silent bool
}

// Serve answers on conn until it is closed.
func (s *Server) Serve(conn net.PacketConn) {
	packet := make([]byte, 1500)
	for {
		n, from, err := conn.ReadFrom(packet)
		if err != nil {
			return
		}
		var message dnsmessage.Message
		if message.Unpack(packet[:n]) != nil || len(message.Questions) != 1 || !s.note(message.Questions[0]) {
			continue
		}
		s.answer(&message)
		if answer, err := message.Pack(); err == nil {
			_, _ = conn.WriteTo(answer, from)
		}
	}
}

func name(question dnsmessage.Question) string {
	return strings.TrimSuffix(strings.ToLower(question.Name.String()), ".")
}

func (s *Server) note(question dnsmessage.Question) (answers bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, name(question))
	return !s.silent
}

func (s *Server) answer(message *dnsmessage.Message) {
	question := message.Questions[0]
	message.Response, message.RecursionAvailable = true, true
	address, known := s.Hosts[name(question)]
	switch {
	case !known:
		message.RCode = dnsmessage.RCodeNameError
	case question.Type == dnsmessage.TypeA:
		header := dnsmessage.ResourceHeader{Name: question.Name, Class: dnsmessage.ClassINET, TTL: 60}
		message.Answers = []dnsmessage.Resource{{Header: header, Body: &dnsmessage.AResource{A: address.As4()}}}
	}
}

// Silence lets the server answer nothing, or answer again.
func (s *Server) Silence(silent bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.silent = silent
}

// Asked returns the names that were asked for.
func (s *Server) Asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}
