package route

import (
	"errors"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// TestAllowed goes through every kind, purpose and content. A new kind or purpose is
// refused until somebody writes its line here and in Allowed.
func TestAllowed(t *testing.T) {
	purposes := []Purpose{ForSite, ForCheck, "upload", ""}
	for _, kind := range append(Kinds(), "tor", "") {
		for _, purpose := range purposes {
			for _, login := range []bool{false, true} {
				for _, plain := range []bool{false, true} {
					want := purpose == ForSite || purpose == ForCheck
					switch kind {
					case Direct, Proxy, WireGuard, OpenVPN:
					case Public:
						want = want && !login && !plain
					default:
						want = false
					}
					err := Allowed(kind, Use{Purpose: purpose, Login: login, Plain: plain})
					if (err == nil) != want || err != nil && !errors.Is(err, domain.ErrRouteNotAllowed) {
						t.Errorf("Allowed(%q, %q, login %t, plain %t) = %v, want allowed: %t", kind, purpose, login, plain, err, want)
					}
				}
			}
		}
	}
}

func TestPublicTarget(t *testing.T) {
	for _, address := range []string{
		"www.youtube.com:443", "example.org:80", "8.8.8.8:443", "[2606:4700::1111]:443", "xn--bcher-kva.example.net:443",
	} {
		if err := publicTarget(address); err != nil {
			t.Errorf("publicTarget(%q) = %v", address, err)
		}
	}
	for _, address := range []string{
		"127.0.0.1:80", "[::1]:80", "10.0.0.1:80", "172.16.0.1:1", "192.168.1.1:443", "169.254.169.254:80", "100.64.0.1:80",
		"[fe80::1]:80", "[fe80::1%25eth0]:80", "[fd00::1]:80", "[::ffff:127.0.0.1]:80", "[::ffff:10.0.0.1]:80", "[64:ff9b::a00:1]:80",
		"0.0.0.0:80", "255.255.255.255:80", "224.0.0.1:80", "localhost:8091", "LOCALHOST.:80", "app.localhost:80", "server:80",
		"nas.local:80", "metadata.google.internal:80", "router.home.arpa:80", "127.1:80", "2130706433:80", "0x7f.1:80", "0x7f000001:80",
		"example.org", ":80", "",
	} {
		if err := publicTarget(address); err == nil {
			t.Errorf("publicTarget(%q) allows it", address)
		}
	}
}
