//go:build journeys && linux

package journeys

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routewg/wgtest"
)

// vpnFile is the file of the VPN in the config directory.
const vpnFile = "home.conf"

// useVPN gives the user a WireGuard server, which knows the video sites and nothing else,
// and its wg-quick file. The commands in the file would create witness.
func (w *world) useVPN() (peer *wgtest.Peer, witness string) {
	w.t.Helper()
	sites := map[string]string{}
	for _, host := range videoHosts() {
		sites[host+":443"] = "127.0.0.1:443"
	}
	peer = (&wgtest.Peer{Sites: sites, From: homeAddress}).Start(w.t)
	witness = filepath.Join(w.home, "witness")
	if err := os.MkdirAll(w.configDir(), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.configDir(), vpnFile), []byte(peer.File(witness)), 0o600); err != nil {
		w.t.Fatal(err)
	}
	w.always = []string{"routes:", "  order: [home]", "  named:", "    home: {type: wireguard, file: " + vpnFile + "}"}
	return peer, witness
}

// network returns what a VPN could change on this computer.
func network(t *testing.T) string {
	t.Helper()
	var all strings.Builder
	for _, file := range []string{"/proc/net/route", "/proc/net/ipv6_route", "/etc/resolv.conf", "/proc/net/dev"} {
		text, err := os.ReadFile(file) // #nosec G304 -- a fixed list
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if file == "/proc/net/dev" { // the names only, the counters change
			for line := range strings.Lines(string(text)) {
				name, _, _ := strings.Cut(line, ":")
				all.WriteString(name + "\n")
			}
			continue
		}
		for line := range strings.Lines(string(text)) {
			fields := strings.Fields(line)
			if file == "/proc/net/ipv6_route" && len(fields) > 7 {
				fields = slices.Delete(fields, 6, 8) // how often the route is used
			}
			all.WriteString(strings.Join(fields, " ") + "\n")
		}
	}
	return all.String()
}

// vpnServer is a VPN server in the test.
type vpnServer interface {
	Endpoint() string
	Secrets() []string
	Asked() []string
	Stop()
}

func checkTunnelNames(t *testing.T, peer vpnServer) {
	t.Helper()
	names := peer.Asked()
	if len(names) == 0 {
		t.Error("no name was looked up in the tunnel")
	}
	for _, name := range names {
		if !slices.Contains(videoHosts(), name) {
			t.Errorf("the DNS server in the tunnel was asked for %s", name)
		}
	}
}

// carriesTheDownloads archives by hand and records a stream with the server, on a
// computer that cannot look up the video sites, and uses other commands beside the server,
// which share its tunnel. ignored are the settings in the file that have no effect.
func (w *world) carriesTheDownloads(peer vpnServer, kind, ignored string) {
	w.t.Helper()
	w.forgetSites()
	before := network(w.t)
	for _, secret := range peer.Secrets() {
		defer watchArguments(w.t, secret)()
	}
	w.saveKeys(secretKey)
	w.writeConfig(quickServer()...)
	const id, live, beside = "tunnelVid_1", "tunnelLive1", "tunnelVid_2"
	w.site.publish(video{id: id, title: "Through a VPN"}, video{id: beside, title: "Beside the server"})
	w.expect("routes", w.must(0, "routes"), "1. home: "+kind+" "+peer.Endpoint(), "works",
		"without effect in its file: "+ignored, "Nothing connects directly")
	w.expect("archive", w.must(0, "archive", watchURL(id)), "1 done")
	checkItem(w, "youtube-"+id, id)
	w.checkWays(homeAddress)

	server, stream := w.recordStream(live)
	w.expect("routes beside the server", w.must(0, "routes"), "works")
	w.expect("archive beside the server", w.must(0, "archive", watchURL(beside)), "1 done")
	stream.resume()
	w.streamArchived(live)
	w.expect("the log", server.out.String(), "have no effect", ignored)
	server.stop()
	w.checkWays(homeAddress)
	checkTunnelNames(w.t, peer)
	for _, secret := range peer.Secrets() {
		w.checkNoSecret(secret)
	}
	if after := network(w.t); after != before {
		w.t.Errorf("the network of the computer changed from\n%s\nto\n%s", before, after)
	}
}

func TestWireGuardCarriesTheDownloads(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		peer, witness := w.useVPN()
		w.carriesTheDownloads(peer, "WireGuard", "PostUp, PostDown, Table")
		if _, err := os.Stat(witness); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a command in the file ran: %v", err)
		}
	})
}

// failsClosed lets the VPN server vanish in the middle of a download, while the sites can
// be reached without it. When it is back, the video is archived by itself.
func (w *world) failsClosed(peer vpnServer, comeBack func() error) {
	w.t.Helper()
	w.saveKeys(secretKey)
	w.writeConfig(quickServer()...)
	const id = "tunnelVid_3"
	w.site.publish(video{id: id, title: "Cut off"})
	gone := make(chan struct{})
	var once bool
	w.site.mu.Lock()
	w.site.onMedia = func(string) {
		if !once {
			once = true
			close(gone)
			peer.Stop()
		}
	}
	w.site.mu.Unlock()
	server := w.startServer()
	w.must(0, "jobs", "add", watchURL(id))
	<-gone
	w.eventually(90*time.Second, "the reason", func() error {
		return contains(w.must(0, "jobs", "show", w.jobs()[0].id), "no route to the video sites works")
	})
	asked := len(w.site.history())
	w.expect("routes", w.must(0, "routes"), "does not work", "VPN server does not answer")
	w.expect("archive", w.must(3, "archive", watchURL("tunnelVid_4")), "no route to the video sites works")
	time.Sleep(5 * time.Second)
	if again := w.site.history()[asked:]; len(again) > 0 {
		w.t.Errorf("asked without a route:\n%s", joinLines(again))
	}
	if err := comeBack(); err != nil {
		w.t.Fatal(err)
	}
	w.eventually(4*time.Minute, "the video after the return of the VPN", func() error {
		return contains(joinLines(w.archive.stored("youtube-"+id)), id+".mp4")
	})
	server.stop()
	w.checkWays(homeAddress)
	checkTunnelNames(w.t, peer)
}

func TestWireGuardFailsClosed(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		peer, _ := w.useVPN()
		w.failsClosed(peer, peer.Return)
	})
}
