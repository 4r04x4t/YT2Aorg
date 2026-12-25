package wire

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/tools"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

func itemsByName(items []cli.CheckItem) map[string]cli.CheckItem {
	got := map[string]cli.CheckItem{}
	for _, it := range items {
		got[it.Name] = it
	}
	return got
}

// checkRendersInBothLanguages fails when a message of it has no text.
func checkRendersInBothLanguages(t *testing.T, it cli.CheckItem) {
	t.Helper()
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{it.DetailKey, it.HintKey} {
		for _, lang := range i18n.Supported() {
			if text := bundle.T(lang, key, nil); key != "" && text == key {
				t.Errorf("%s: %s has no text", lang, key)
			}
		}
	}
	if strings.ContainsAny(it.Detail+it.Hint, "{}") {
		t.Errorf("unfinished text in %+v", it)
	}
}

// The user has to learn how much space is missing, not only that some is.
func TestCheckNamesTheReserve(t *testing.T) {
	cfg := config.Default()
	cfg.WorkDir, cfg.Reserve = t.TempDir(), 1<<62
	it := workDirItem(cfg, config.Paths{})
	checkRendersInBothLanguages(t, it)
	if it.OK || !strings.Contains(it.Detail, cfg.Reserve.String()) || !strings.Contains(it.Detail, "reserve") ||
		!strings.Contains(it.Detail, cfg.WorkDir) || !strings.Contains(it.Hint, "work_dir") || !strings.Contains(it.Hint, "reserve") {
		t.Errorf("item = %+v", it)
	}
}

// "ok" beside a path means that there is a file. Without one the defaults apply.
func TestCheckTellsWhenThereIsNoConfigFile(t *testing.T) {
	paths := config.Paths{Config: t.TempDir()}
	it := configItem(paths, "", nil)
	checkRendersInBothLanguages(t, it)
	if !it.OK || !strings.Contains(it.Detail, paths.ConfigFile()) || !strings.Contains(it.Detail, "default") {
		t.Errorf("without a file: %+v", it)
	}
	if err := os.WriteFile(paths.ConfigFile(), []byte("streams: mux\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if it := configItem(paths, "", nil); !it.OK || it.Detail != paths.ConfigFile() {
		t.Errorf("with a file: %+v", it)
	}
}

// Only archive.org's own refusal makes keys bad. Without keys there is nothing
// to ask, and an outage says nothing about them.
func TestCheckAsksArchiveAboutTheKeys(t *testing.T) {
	for _, tt := range []struct {
		name     string
		keys     bool
		answer   string // "" stands for an unreachable archive
		requests int32
		ok       bool
		says     string
	}{
		{name: "no keys", says: "not configured"},
		{name: "accepted", keys: true, answer: `{"authorized":true,"username":"me@example.org"}`, requests: 1, ok: true, says: "from "},
		{name: "rejected", keys: true, answer: `{"authorized":false}`, requests: 1, says: "rejected"},
		{name: "outage", keys: true, answer: `{"error":"please try again later"}`, requests: 1, ok: true, says: "did not say"},
		{name: "unreachable", keys: true, ok: true, says: "did not say"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				_, _ = w.Write([]byte(tt.answer))
			}))
			defer server.Close()
			if tt.answer == "" {
				server.Close()
			}
			sys, _ := testSystem(t)
			sys.ArchiveOptions = []iarchive.Option{iarchive.WithS3URL(server.URL), iarchive.WithHTTPClient(server.Client())}
			w := &wiring{sys: sys}
			if tt.keys {
				if _, err := w.SaveCredentials(t.Context(), "ACCESSKEY1", "SECRETKEY1"); err != nil {
					t.Fatal(err)
				}
			}
			paths, err := w.paths()
			if err != nil {
				t.Fatal(err)
			}
			items, err := w.Check(t.Context(), paths)
			if err != nil {
				t.Fatal(err)
			}
			it := itemsByName(items)["Internet Archive keys"]
			if it.OK != tt.ok || it.Optional || !strings.Contains(it.Detail, tt.says) || (it.Hint == "") != tt.ok {
				t.Errorf("item = %+v, want ok=%t and %q", it, tt.ok, tt.says)
			}
			if strings.Contains(it.Detail+it.Hint, "KEY1") {
				t.Errorf("item shows a key: %+v", it)
			}
			if requests.Load() != tt.requests {
				t.Errorf("requests = %d, want %d", requests.Load(), tt.requests)
			}
			checkRendersInBothLanguages(t, it)
		})
	}
}

func TestReadinessNamesTheCookiesFile(t *testing.T) {
	sys, home := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	cookies := filepath.Join(home, "cookies.txt")
	if err := os.WriteFile(cookies, []byte("# Netscape HTTP Cookie File\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, path string
		present    bool
		ok         bool
	}{
		{name: "not configured", ok: true},
		{name: "usable", path: cookies, present: true, ok: true},
		{name: "missing", path: cookies + "x", present: true},
		{name: "directory", path: home, present: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.Web.Enabled = false // it asks for a complete setup, which includes Deno
			cfg.Cookies = tt.path
			status, err := w.serverStatus(t.Context(), cfg, paths)
			if err != nil {
				t.Fatal(err)
			}
			it, present := itemsByName(status.Checks)["cookies file"]
			if present != tt.present || status.Ready != tt.ok || present && (it.OK != tt.ok || !strings.Contains(it.Detail, tt.path)) {
				t.Errorf("ready = %t, item = %+v (present %t); want ok=%t", status.Ready, it, present, tt.ok)
			}
			if !tt.ok && it.Hint == "" {
				t.Error("no hint for a cookies file that cannot be used")
			}
			checkRendersInBothLanguages(t, it)
		})
	}
}

// `yt2aorg check` reads the same setting from the file. Without keys, it asks
// nobody.
func TestCheckReportsAMistypedCookiesPath(t *testing.T) {
	sys, home := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureDirs(paths.Config); err != nil {
		t.Fatal(err)
	}
	typo := filepath.Join(home, "typo.txt")
	if err := os.WriteFile(paths.ConfigFile(), []byte("cookies: '"+typo+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := w.Check(t.Context(), paths)
	if err != nil {
		t.Fatal(err)
	}
	if it := itemsByName(items)["cookies file"]; it.OK || it.Hint == "" || !strings.Contains(it.Detail, typo) {
		t.Errorf("check does not report the mistyped path: %+v", it)
	}
}

// Joining video and audio needs ffmpeg; without it every such job would fail
// after the server said that it is ready.
func TestReadinessNeedsFFmpegToJoinStreams(t *testing.T) {
	for _, tt := range []struct {
		streams   string
		installed bool
		ready     bool
	}{
		{"mux", true, true}, {"mux", false, false}, {"", false, false}, {"separate", false, true},
	} {
		sys, _ := testSystem(t)
		w := &wiring{sys: sys}
		paths, err := w.paths()
		if err != nil {
			t.Fatal(err)
		}
		fakeYtDlp(t, w, paths)
		if !tt.installed {
			if err := os.Remove(filepath.Join(w.tools(paths).BinDir(), toolFile("ffmpeg"))); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
			t.Fatal(err)
		}
		cfg := config.Default()
		cfg.Web.Enabled = false
		cfg.Streams = tt.streams
		status, err := w.serverStatus(t.Context(), cfg, paths)
		if err != nil {
			t.Fatal(err)
		}
		it := itemsByName(status.Checks)["ffmpeg"]
		if status.Ready != tt.ready || it.OK != tt.installed {
			t.Errorf("streams %q, installed %t: ready = %t, item = %+v", tt.streams, tt.installed, status.Ready, it)
		}
		if it.OK {
			continue
		}
		if needed := tt.streams != "separate"; it.Optional == needed || strings.Contains(it.Hint, "streams: separate") != needed {
			t.Errorf("streams %q: item = %+v, want it needed: %t", tt.streams, it, needed)
		}
		checkRendersInBothLanguages(t, it)
	}
}

// The server also starts when the disk is full: its queue waits for room, and the bot
// can tell what is wrong. A work directory that cannot be used is another matter. What
// the start says about the keys is not more than it knows.
func TestServerStartsWithAFullDisk(t *testing.T) {
	sys, home := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		change          func(*config.Config)
		ready, ok, warn bool
	}{
		"enough room":     {func(*config.Config) {}, true, true, false},
		"full disk":       {func(cfg *config.Config) { cfg.Reserve = 1 << 62 }, true, false, true},
		"not a directory": {func(cfg *config.Config) { cfg.WorkDir = filepath.Join(file, "work") }, false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := config.Default()
			cfg.Web.Enabled = false // see TestFullDiskDoesNotStopTheServer for the other one
			tt.change(&cfg)
			status, err := w.serverStatus(t.Context(), cfg, paths)
			if err != nil {
				t.Fatal(err)
			}
			it := itemsByName(status.Checks)["work directory"]
			if status.Ready != tt.ready || it.OK != tt.ok || it.Optional != tt.warn {
				t.Errorf("ready = %t, item = %+v", status.Ready, it)
			}
			keys := itemsByName(status.Checks)["Internet Archive keys"]
			if !keys.OK || !strings.Contains(keys.Detail, "not checked yet") {
				t.Errorf("keys = %+v", keys)
			}
			checkRendersInBothLanguages(t, keys)
		})
	}
}

func toolFile(name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// fakeTools makes Detect find the named tools without running anything.
func fakeTools(t *testing.T, w *wiring, paths config.Paths, names ...string) {
	t.Helper()
	dir := w.tools(paths).BinDir()
	if err := ensureDirs(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, toolFile(name)), []byte("#!/bin/sh\necho 2026.12.06\n"), 0o700); err != nil { //nolint:gosec // test executable
			t.Fatal(err)
		}
	}
	w.sys.ToolOptions = append(w.sys.ToolOptions, tools.WithRunner(
		func(context.Context, string, ...string) ([]byte, error) { return []byte("2026.12.06\n"), nil },
	))
}
