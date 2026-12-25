//go:build integration

package ytdlp

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy/proxytest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routetest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routewg/wgtest"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// TestIntegrationLoopbackRoute downloads with the real yt-dlp and ffmpeg from a site
// whose name only the proxy knows: whoever asked for it in another way would get
// nothing. The proxy notes every name.
func TestIntegrationLoopbackRoute(t *testing.T) {
	site := newMediaSite(t)
	for _, scheme := range []string{"http", "socks5", "socks5h"} {
		for name, tt := range map[string]struct {
			page  string
			extra []string
		}{
			"file":           {"page.html", nil},
			"dash":           {"dash.mpd", nil},
			"hls by yt-dlp":  {"index.m3u8", []string{"--downloader", "m3u8:native"}},
			"hls by ffmpeg":  {"index.m3u8", []string{"--downloader", "m3u8:ffmpeg"}},
			"many fragments": {"index.m3u8", []string{"--concurrent-fragments", "4"}},
		} {
			t.Run(scheme+" "+name, func(t *testing.T) {
				proxy := (&proxytest.Proxy{Scheme: scheme, User: "owner", Password: "pa:ss@", Sites: map[string]string{
					"media.test:80": site.Listener.Addr().String(),
				}}).Start(t)
				routes := routetest.New(t, routetest.Line{Name: "home", Proxy: proxy})
				r := realRunner(t, Options{ExtraArgs: tt.extra, Routes: routes.Gate, TempDir: t.TempDir()})
				opts := domain.FetchOptions{Route: domain.NewRouteTicket()}
				if _, err := r.Probe(t.Context(), "http://media.test/"+tt.page, opts); err != nil {
					t.Fatal(err)
				}
				if _, err := r.Download(t.Context(), "http://media.test/"+tt.page, t.TempDir(), opts); err != nil {
					t.Fatal(err)
				}
				for _, asked := range proxy.Asked() {
					if asked != "media.test:80" {
						t.Errorf("the proxy was asked for %s", asked)
					}
				}
			})
		}
	}
}

// TestIntegrationWireGuard downloads with the real yt-dlp and ffmpeg through a WireGuard
// server in the test. The name and the address of the site exist only behind it. Then the
// server vanishes in the middle of a download, and nothing may reach the site after that.
func TestIntegrationWireGuard(t *testing.T) {
	site := newMediaSite(t)
	for name, tt := range map[string]struct {
		page  string
		extra []string
		only6 bool
	}{
		"file":          {"page.html", nil, false},
		"dash":          {"dash.mpd", nil, false},
		"hls by yt-dlp": {"index.m3u8", []string{"--downloader", "m3u8:native"}, false},
		"hls by ffmpeg": {"index.m3u8", []string{"--downloader", "m3u8:ffmpeg"}, false},
		"IPv6":          {"index.m3u8", []string{"--downloader", "m3u8:ffmpeg"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			peer := (&wgtest.Peer{Only6: tt.only6, Sites: map[string]string{"media.test:80": site.Listener.Addr().String()}}).Start(t)
			routes := routetest.New(t, routetest.Line{Name: "home", VPN: peer})
			r := realRunner(t, Options{ExtraArgs: tt.extra, Routes: routes.Gate, TempDir: t.TempDir()})
			opts := domain.FetchOptions{Route: domain.NewRouteTicket()}
			if _, err := r.Download(t.Context(), "http://media.test/"+tt.page, t.TempDir(), opts); err != nil {
				t.Fatal(err)
			}
			if asked := slices.Compact(peer.Asked()); !slices.Equal(asked, []string{"media.test"}) {
				t.Errorf("names in the tunnel: %v", asked)
			}
		})
	}
	site.set(time.Second, nil)
	for _, downloader := range []string{"native", "ffmpeg"} {
		t.Run("cut off with "+downloader, func(t *testing.T) {
			peer := (&wgtest.Peer{Sites: map[string]string{"media.test:80": site.Listener.Addr().String()}}).Start(t)
			routes := routetest.New(t, routetest.Line{Name: "home", VPN: peer})
			r := realRunner(t, Options{Routes: routes.Gate, ExtraArgs: []string{
				"--downloader", "m3u8:" + downloader, "--retries", "1", "--fragment-retries", "1", "--retry-sleep", "0",
			}})
			before := site.count("seg1.ts")
			go func() {
				for site.count("seg1.ts") == before && t.Context().Err() == nil {
					time.Sleep(10 * time.Millisecond)
				}
				peer.Stop()
			}()
			if _, err := r.Download(t.Context(), "http://media.test/index.m3u8", t.TempDir(), domain.FetchOptions{}); !errors.Is(err, domain.ErrRouteDown) {
				t.Errorf("the download: %v", err)
			}
			total := site.count("index.m3u8")
			if _, err := r.Probe(t.Context(), "http://media.test/index.m3u8", domain.FetchOptions{}); !errors.Is(err, domain.ErrRouteDown) {
				t.Errorf("the next run: %v", err)
			}
			if site.count("index.m3u8") != total {
				t.Error("a request came without the route")
			}
		})
	}
}

// TestIntegrationLoopbackRouteFailsClosed cuts the route in the middle of a download by
// both downloaders. The site counts the requests, and none may come after that.
func TestIntegrationLoopbackRouteFailsClosed(t *testing.T) {
	site := newMediaSite(t)
	site.set(time.Second, nil)
	for _, downloader := range []string{"native", "ffmpeg"} {
		t.Run(downloader, func(t *testing.T) {
			proxy := (&proxytest.Proxy{Scheme: "http", Sites: map[string]string{"media.test:80": site.Listener.Addr().String()}}).Start(t)
			routes := routetest.New(t, routetest.Line{Name: "home", Proxy: proxy})
			r := realRunner(t, Options{Routes: routes.Gate, ExtraArgs: []string{
				"--downloader", "m3u8:" + downloader, "--retries", "1", "--fragment-retries", "1", "--retry-sleep", "0",
			}})
			before := site.count("seg1.ts")
			cut := time.AfterFunc(20*time.Second, proxy.Stop)
			defer cut.Stop()
			go func() {
				for site.count("seg1.ts") == before && t.Context().Err() == nil {
					time.Sleep(10 * time.Millisecond)
				}
				proxy.Stop()
			}()
			_, err := r.Download(t.Context(), "http://media.test/index.m3u8", t.TempDir(), domain.FetchOptions{})
			if err == nil {
				t.Fatal("the download succeeded without its route")
			}
			t.Logf("the error says: %v", err)
			total := site.count("seg0.ts") + site.count("seg1.ts") + site.count("seg2.ts") + site.count("seg3.ts") + site.count("index.m3u8")
			if _, err := r.Probe(t.Context(), "http://media.test/index.m3u8", domain.FetchOptions{}); !errors.Is(err, domain.ErrRouteDown) {
				t.Errorf("the next run: %v", err)
			}
			if after := site.count("seg0.ts") + site.count("seg1.ts") + site.count("seg2.ts") + site.count("seg3.ts") + site.count("index.m3u8"); after != total {
				t.Errorf("%d requests came without the route", after-total)
			}
		})
	}
}
