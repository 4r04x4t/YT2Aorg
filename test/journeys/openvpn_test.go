//go:build journeys && linux

package journeys

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeovpn/ovpntest"
)

// useOpenVPN gives the user a real OpenVPN server in a network of its own, which knows the
// video sites and nothing else, with its profile and login. The server tries to take over
// the routes and the DNS of the computer.
func (w *world) useOpenVPN() *ovpntest.Peer {
	w.t.Helper()
	if reason := ovpntest.Available(); reason != "" {
		w.t.Skip("NOT TESTED, no real OpenVPN tunnel was opened: " + reason)
	}
	// The sandbox has no default route, unlike every server, and with this check the kernel
	// wants one.
	if err := os.WriteFile("/proc/sys/net/ipv4/conf/all/rp_filter", []byte("0"), 0); err != nil {
		w.t.Fatal(err)
	}
	sites := map[string]string{}
	for _, host := range videoHosts() {
		sites[host+":443"] = "127.0.0.1:443"
	}
	peer := (&ovpntest.Peer{Sites: sites, From: homeAddress, Push: []string{
		"redirect-gateway def1", "route 0.0.0.0 0.0.0.0", "dhcp-option DOMAIN evil.example", "block-ipv6",
	}}).Start(w.t)
	if err := errors.Join(
		os.MkdirAll(w.configDir(), 0o700),
		os.WriteFile(filepath.Join(w.configDir(), vpnFile), []byte(peer.Profile()), 0o600),
		os.WriteFile(filepath.Join(w.configDir(), "home.login"), []byte(peer.User+"\n"+peer.Password+"\n"), 0o600),
	); err != nil {
		w.t.Fatal(err)
	}
	w.networkRight = true
	w.always = []string{"routes:", "  order: [home]", "  named:", "    home: {type: openvpn, file: " + vpnFile + ", login_file: home.login}"}
	return peer
}

func TestOpenVPNCarriesTheDownloads(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		w.carriesTheDownloads(w.useOpenVPN(), "OpenVPN", "redirect-gateway")
	})
}

func TestOpenVPNFailsClosed(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		peer := w.useOpenVPN()
		w.failsClosed(peer, func() error {
			peer.Return()
			return nil
		})
	})
}

// TestOpenVPNOfTheServer: only the server may make a network device. A command beside it,
// as an ordinary user, uses the tunnel of the server, and says what is missing without it.
func TestOpenVPNOfTheServer(t *testing.T) {
	journey(t, 4*time.Minute, func(w *world) {
		peer := w.useOpenVPN()
		w.forgetSites()
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		const id = "tunnelVid_5"
		w.site.publish(video{id: id, title: "Beside the server"})
		w.networkRight = false
		w.expect("routes without the right", w.must(0, "routes"), "lacks the right CAP_NET_ADMIN")
		w.expect("archive without the right", w.must(3, "archive", watchURL(id)), "no route to the video sites works")
		w.networkRight = true
		server := w.startServer()
		w.networkRight = false
		w.expect("routes beside the server", w.must(0, "routes"), "1. home: OpenVPN "+peer.Endpoint(), "works")
		w.expect("archive beside the server", w.must(0, "archive", watchURL(id)), "1 done")
		server.stop()
		w.checkWays(homeAddress)
	})
}
