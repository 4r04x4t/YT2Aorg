package ytdlp

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// TestRecordHidesParentSecretsFromChildren looks at the environment every live
// process really received, not at the one the recorder meant to pass.
func TestRecordHidesParentSecretsFromChildren(t *testing.T) {
	const marker = "marker-secret-value"
	for _, key := range []string{
		"YT2AORG_TELEGRAM_TOKEN", "IA_ACCESS_KEY_ID", "IA_SECRET_ACCESS_KEY", "UNRELATED_SECRET", "http_proxy",
	} {
		t.Setenv(key, marker)
	}
	setup := newLiveSetup(t, []fakeRun{{Fragments: 5}}, []fakeRun{{Fragments: 5}})
	setup.request.Chat = domain.ChatMessages
	setup.site.Probes[0].Chat = true
	setup.mustRecord()
	for _, tool := range []string{"yt-dlp", "ffmpeg"} {
		calls := setup.calls(tool)
		if len(calls) < 2 {
			t.Fatalf("%s ran %d times", tool, len(calls))
		}
		for _, call := range calls {
			for _, entry := range call.Env {
				if key, value, _ := strings.Cut(entry, "="); strings.Contains(value, marker) {
					t.Errorf("%s inherited %s", tool, key)
				}
			}
			if tool == "ffmpeg" && !slices.Contains(call.Env, "no_proxy=127.0.0.1") {
				t.Error("ffmpeg may send its loopback input to a proxy")
			}
		}
	}
}

// yt-dlp writes the cookie file when it ends. With the operator's own file, a
// recording of many hours would replace newer cookies by old ones.
func TestRecordGivesEveryProcessItsOwnCookies(t *testing.T) {
	t.Parallel()
	const cookies = "# Netscape HTTP Cookie File\n.example.test\tTRUE\t/\tTRUE\t0\tsid\tcookie-secret\n"
	setup := newLiveSetup(t, []fakeRun{{Fragments: 5}}, []fakeRun{{Fragments: 5}})
	setup.request.Fetch = domain.FetchOptions{
		CookiesFile: filepath.Join(t.TempDir(), "own-cookies.txt"),
		Proxy:       "socks5://user:proxy-secret@proxy.test:1080",
	}
	if err := os.WriteFile(setup.request.Fetch.CookiesFile, []byte(cookies), 0o600); err != nil {
		t.Fatal(err)
	}
	setup.mustRecord()
	seen := map[string]bool{setup.request.Fetch.CookiesFile: true}
	for _, call := range setup.calls("yt-dlp") {
		path := argValue(call.Args, "--cookies")
		if path == "" || seen[path] {
			t.Errorf("cookie file %q is missing or shared", path)
		}
		seen[path] = true
		if strings.Contains(strings.Join(call.Args, " "), "-secret") {
			t.Errorf("secret in arguments: %q", call.Args)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("cookie copy was not removed: %v", err)
		}
	}
	if len(seen) < 5 {
		t.Errorf("checked only %d processes", len(seen)-1)
	}
	if data, err := os.ReadFile(setup.request.Fetch.CookiesFile); err != nil || string(data) != cookies {
		t.Errorf("the cookie file changed: %q, %v", data, err)
	}
}

func TestPrivateLiveCookiesAreReadableByTheOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	own := filepath.Join(t.TempDir(), "cookies.txt")
	if err := os.WriteFile(own, []byte("cookies"), 0o644); err != nil { //nolint:gosec // G306: the test needs a file others can read
		t.Fatal(err)
	}
	fetch, err := privateLiveCookies(dir, domain.FetchOptions{CookiesFile: own})
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(fetch.CookiesFile)
	if err != nil || filepath.Dir(fetch.CookiesFile) != dir {
		t.Fatalf("copy = %q, %v", fetch.CookiesFile, err)
	}
	if filepath.Separator == '/' && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode())
	}
	missing := filepath.Join(dir, "private-place", "missing.txt")
	if _, err := privateLiveCookies(dir, domain.FetchOptions{CookiesFile: missing}); err == nil || strings.Contains(err.Error(), "private-place") {
		t.Errorf("error = %v, want one without the path", err)
	}
}

// yt-dlp passes the cookies of an HLS server to its own ffmpeg as an argument,
// where every local user can read them.
func TestRecordRefusesToExposeCookies(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	setup.request.Fetch.CookiesFile = filepath.Join(t.TempDir(), "cookies.txt")
	cookies := "#HttpOnly_.media.test\tTRUE\t/\tTRUE\t0\tsid\tsecret\n.other.test\tTRUE\t/\tTRUE\t0\tvisitor\tsecret\n"
	if err := os.WriteFile(setup.request.Fetch.CookiesFile, []byte(cookies), 0o600); err != nil {
		t.Fatal(err)
	}
	format := liveFormat{ID: "hls", Protocol: "m3u8_native", Video: "avc1", Audio: "mp4a"}
	setup.site.Formats = map[string]fakeFormat{exactFormat("hls"): {
		Kinds: []string{"video", "audio"}, Fragment: 2, Runs: []fakeRun{{Fragments: 4}},
	}}
	for value, refused := range map[string]bool{
		"sid=secret; Domain=.media.test; Path=/":   true,
		"visitor=1; Domain=.media.test; Path=/":    false, // set by the site itself
		"sid=1; Domain=.elsewhere.test; Path=/":    false,
		"":                                         false,
		"other=2; Domain=other.test; visitor=true": true,
	} {
		format.Cookies = value
		setup.site.Probes = []fakeProbe{{Status: "is_live", Formats: []liveFormat{format}}, {Status: "was_live", Formats: []liveFormat{format}}}
		setup.site.Dir, setup.request.Dir, setup.request.ResumeSequence = t.TempDir(), t.TempDir(), 1
		_, err := setup.record(t.Context())
		if got := err != nil; got != refused {
			t.Errorf("cookies %q: error = %v, want refusal %t", value, err, refused)
		}
		if refused && len(setup.downloads()) != 0 {
			t.Errorf("cookies %q: the download was started", value)
		}
	}
}

func TestCookiesReachReportsAnUnreadableFile(t *testing.T) {
	t.Parallel()
	if _, err := cookiesReach(filepath.Join(t.TempDir(), "missing"), nil); err == nil {
		t.Fatal("missing cookie file accepted")
	}
}
