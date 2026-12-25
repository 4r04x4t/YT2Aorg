//go:build journeys && linux

package journeys

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy/proxytest"
)

const (
	routePassword = "MARKER-of-the-proxy" // #nosec G101 -- the login of a fake proxy
	// homeAddress and officeAddress are where the sites see the two proxies.
	homeAddress, officeAddress = "127.0.0.2", "127.0.0.3"
)

func videoHosts() []string { return []string{youtubeHost, mediaHost, imageHost} }

// useRoutes gives the user two proxies and names them in the settings.
func (w *world) useRoutes(order ...string) (home, office *proxytest.Proxy) {
	w.t.Helper()
	sites := map[string]string{}
	for _, host := range append(videoHosts(), archiveHost, s3Host, telegramHost) {
		sites[host+":443"] = "127.0.0.1:443"
	}
	home = (&proxytest.Proxy{Scheme: "http", User: "erika", Password: routePassword, From: homeAddress, Sites: sites}).Start(w.t)
	office = (&proxytest.Proxy{Scheme: "socks5", From: officeAddress, Sites: sites}).Start(w.t)
	if err := os.MkdirAll(w.configDir(), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.configDir(), "home.login"), []byte("erika\n"+routePassword+"\n"), 0o600); err != nil {
		w.t.Fatal(err)
	}
	w.always = []string{
		"routes:", "  order: [" + strings.Join(order, ", ") + "]", "  named:",
		"    home: {type: proxy, address: '" + home.URL().String() + "', login_file: home.login}",
		"    office: {type: proxy, address: '" + office.URL().String() + "'}",
	}
	return home, office
}

// forgetSites makes the names of the video sites unknown to the computer, so that only a
// proxy can reach them. Whoever asks this computer for them fails.
func (w *world) forgetSites() {
	w.t.Helper()
	hosts, err := os.ReadFile("/etc/hosts")
	if err != nil {
		w.t.Fatal(err)
	}
	for _, name := range append(videoHosts(), "youtube.com", "youtu.be") {
		hosts = bytes.ReplaceAll(hosts, []byte(" "+name+" "), []byte(" "))
	}
	if err := os.WriteFile(filepath.Join(w.dir, "hosts"), hosts, 0o644); err != nil { // #nosec G306 G703 -- the test's own directory, read by every user of the sandbox
		w.t.Fatal(err)
	}
}

// from returns the addresses from which hosts were asked.
func (w *world) from(hosts ...string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var found []string
	for _, host := range hosts {
		for address := range w.visits[host] {
			if !slices.Contains(found, address) {
				found = append(found, address)
			}
		}
	}
	slices.Sort(found)
	return found
}

// checkWays fails when a video site was asked in another way than from want, or when
// archive.org was asked through a route.
func (w *world) checkWays(want ...string) {
	w.t.Helper()
	if got := w.from(videoHosts()...); !slices.Equal(got, want) {
		w.t.Errorf("the video sites were asked from %v, want %v", got, want)
	}
	if got := w.from(archiveHost, s3Host, telegramHost); !slices.Equal(got, []string{"127.0.0.1"}) {
		w.t.Errorf("archive.org was asked from %v, want only directly", got)
	}
}

// checkNames fails when a proxy got an address: then this computer had looked it up.
func checkNames(t *testing.T, proxies ...*proxytest.Proxy) {
	t.Helper()
	for _, proxy := range proxies {
		for _, asked := range proxy.Asked() {
			if !slices.Contains([]string{youtubeHost + ":443", mediaHost + ":443", imageHost + ":443"}, asked) {
				t.Errorf("the proxy was asked for %s", asked)
			}
		}
	}
}

// watchArguments looks at the arguments of every process until the returned function is
// called. They are visible to all users of a computer.
func watchArguments(t *testing.T, secret string) (stop func()) {
	done, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			files, _ := filepath.Glob("/proc/[0-9]*/cmdline")
			for _, file := range files {
				if line, err := os.ReadFile(file); err == nil && bytes.Contains(line, []byte(secret)) { // #nosec G304 -- /proc
					t.Errorf("a process has the password in its arguments: %q", line)
					return
				}
			}
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	return func() { close(done); <-ended }
}

// checkNoSecret looks for a password or key everywhere but in the files of its owner.
func (w *world) checkNoSecret(secret string) {
	w.t.Helper()
	for _, program := range w.programs {
		if strings.Contains(program.out.String(), secret) {
			w.t.Errorf("%s printed the password", program.name)
		}
	}
	_ = filepath.WalkDir(w.home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() || filepath.Base(path) == "home.login" || filepath.Base(path) == vpnFile {
			return nil
		}
		if data, err := os.ReadFile(path); err == nil && bytes.Contains(data, []byte(secret)) { // #nosec G304 G122 -- the home of the test
			w.t.Errorf("%s holds the password", path)
		}
		return nil
	})
	if strings.Contains(joinLines(w.archive.history()), secret) {
		w.t.Error("archive.org got the password")
	}
}

// TestRoutesCarryEverythingFromTheSites archives by hand and records a stream with the
// server, on a computer that cannot even look up the names of the video sites.
func TestRoutesCarryEverythingFromTheSites(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		home, office := w.useRoutes("home", "office")
		w.forgetSites()
		stop := watchArguments(t, routePassword)
		defer stop()
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		const id, live = "routedVid_1", "routedLive1"
		w.site.publish(video{id: id, title: "Through a proxy"})
		w.expect("routes", w.must(0, "routes"), "1. home: proxy", "works", "2. office: proxy", "Nothing connects directly")
		w.expect("archive", w.must(0, "archive", watchURL(id)), "1 done")
		checkItem(w, "youtube-"+id, id)
		w.checkWays(homeAddress)

		server, stream := w.recordStream(live)
		stream.resume()
		w.streamArchived(live)
		server.stop()
		w.checkWays(homeAddress)
		checkNames(t, home, office)
		w.checkNoSecret(routePassword)
	})
}

// TestRoutesFailClosed cuts the only route in the middle of a download, while the site
// itself can be reached without it. Nothing may take that way, and the work goes on when
// the route is back.
func TestRoutesFailClosed(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		home, _ := w.useRoutes("home")
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		const id = "routedVid_2"
		w.site.publish(video{id: id, title: "Cut off"})
		cut := make(chan struct{}, 1)
		w.site.mu.Lock()
		w.site.onMedia = func(string) {
			select {
			case cut <- struct{}{}:
				home.Stop()
			default:
			}
		}
		w.site.mu.Unlock()
		server := w.startServer()
		w.must(0, "jobs", "add", watchURL(id))
		w.eventually(time.Minute, "the end of the route", func() error {
			if home.Asked() == nil || len(cut) == 0 {
				return os.ErrNotExist
			}
			return nil
		})
		w.eventually(time.Minute, "the reason", func() error {
			return contains(w.must(0, "jobs", "show", w.jobs()[0].id), "no route to the video sites works")
		})
		waiting := w.jobs()[0]
		if waiting.state != "queued" {
			t.Errorf("job = %+v", waiting)
		}
		asked := len(w.site.history())
		w.expect("routes", w.must(0, "routes"), "does not work", "does not answer")
		w.expect("archive", w.must(3, "archive", watchURL("routedVid_3")), "no route to the video sites works", "yt2aorg routes")
		w.expect("jobs run", w.must(3, "jobs", "run", watchURL("routedVid_4")), "No route to the video sites works")
		time.Sleep(5 * time.Second)
		if again := w.site.history()[asked:]; len(again) > 0 {
			t.Errorf("asked without a route:\n%s", joinLines(again))
		}
		w.checkWays(homeAddress)
		server.stop()

		// The owner allows the direct way now.
		w.site.mu.Lock()
		w.site.onMedia = nil
		w.site.mu.Unlock()
		w.always[1] = "  order: [home, direct]"
		w.writeConfig(quickServer()...)
		again := w.startServer()
		w.must(0, "jobs", "cancel", w.jobs()[0].id)
		w.must(0, "jobs", "retry", waiting.id)
		w.eventually(2*time.Minute, "the video by the direct way", func() error {
			return contains(joinLines(w.archive.stored("youtube-"+id)), id+".mp4")
		})
		again.stop()
		w.checkWays("127.0.0.1", homeAddress)
	})
}

// TestBotCheckOnOneRoute: YouTube suspects one address. The videos go on through the other
// one, each route is asked once, and the pause between two videos stays.
func TestBotCheckOnOneRoute(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		w.useRoutes("home", "office")
		w.site.suspects = map[string]bool{homeAddress: true}
		w.saveKeys(secretKey)
		const pause = 4 * time.Second
		settings := quickServer()
		settings[1] = "rate_limit: {sleep_requests: 0s, sleep_min: " + pause.String() + ", sleep_max: " + pause.String() + "}"
		w.writeConfig(settings...)
		ids := []string{"suspected_1", "suspected_2"}
		w.site.publish(video{id: ids[0], title: "One"}, video{id: ids[1], title: "Two"})
		began := time.Now()
		out := w.must(0, "jobs", "run", watchURL(ids[0]), watchURL(ids[1]))
		w.expect("jobs run", out, "2 done")
		if took := time.Since(began); took < 2*pause {
			t.Errorf("three visits took %s, so a pause of %s was left out", took, pause)
		}
		if refused := w.site.count("by a suspect"); refused != 1 {
			t.Errorf("the suspected route was asked %d times", refused)
		}
		w.expect("routes", w.must(0, "routes"), "rests for youtube.com")

		w.site.suspects = map[string]bool{homeAddress: true, officeAddress: true}
		w.site.publish(video{id: "suspected_3", title: "Three"}, video{id: "suspected_4", title: "Four"})
		before := w.site.count("by a suspect")
		w.expect("with both suspected", w.must(3, "jobs", "run", watchURL("suspected_3"), watchURL("suspected_4")), "bot check")
		w.must(3, "jobs", "run")
		if refused := w.site.count("by a suspect") - before; refused != 1 {
			t.Errorf("asked %s times more, want once through the route that did not rest", strconv.Itoa(refused))
		}
		w.checkWays(homeAddress, officeAddress)
	})
}

// TestColabRefusesRoutes: the program must not go on without the proxy that its user
// believes in.
func TestColabRefusesRoutes(t *testing.T) {
	journey(t, 2*time.Minute, func(w *world) {
		home, _ := w.useRoutes("home")
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		colab := []string{"YT2AORG_PLATFORM=colab"}
		for _, args := range [][]string{
			{"jobs", "run", watchURL("onColab___1")}, {"archive", watchURL("onColab___1")}, {"routes"}, {"routes", "test"},
			{"archive", watchURL("onColab___1"), "--proxy", home.URL().String()},
		} {
			if result := w.runWith(colab, args...); result.code != 1 || !strings.Contains(result.output, "Google Colab") {
				t.Errorf("%v: exit code %d\n%s", args, result.code, result.output)
			}
		}
		if len(home.Asked()) != 0 || len(w.from(videoHosts()...)) != 0 {
			t.Errorf("the proxy was asked for %v, the sites from %v", home.Asked(), w.from(videoHosts()...))
		}
	})
}
