package web

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// allowedHost keeps a page out whose name was pointed at this server (DNS
// rebinding). The port of a loopback address does not matter, because a tunnel
// may use another one.
func (s *Server) allowedHost(host string) bool {
	host = strings.ToLower(host)
	if s.publicHost(host) {
		return true
	}
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		name = host
	} else if port == "" {
		return false
	}
	switch name {
	case "127.0.0.1", "localhost", "::1", "[::1]":
		return true
	}
	return false
}

// publicHost reports whether host is the one of the configured https address.
func (s *Server) publicHost(host string) bool {
	return s.deps.Origin != "" && "https://"+strings.TrimSuffix(strings.ToLower(host), ":443") == s.deps.Origin
}

// overHTTPS makes sure that nobody uses the port directly without HTTPS: where
// other computers can connect and the server has no certificate itself, a
// request must come from a trusted proxy that got it over HTTPS.
func (s *Server) overHTTPS(r *http.Request) bool {
	if s.deps.Local || s.deps.Certificate != nil {
		return true
	}
	proto := r.Header.Values("X-Forwarded-Proto")
	return s.trustedProxy(remoteAddress(r.RemoteAddr)) && len(proto) == 1 && proto[0] == "https"
}

func (s *Server) trustedProxy(address netip.Addr) bool {
	for _, network := range s.deps.Proxies {
		if network.Contains(address) {
			return true
		}
	}
	return false
}
