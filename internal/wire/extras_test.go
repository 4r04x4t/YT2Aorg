package wire

import (
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

func TestRunnerCanArchiveExtras(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	cfg := config.Default()
	cfg.ExtrasTimeout = config.Duration(7 * time.Minute)
	runner, err := w.newRunner(t.Context(), cfg, paths, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	extras := runner.(*app.Archiver).Extras
	if extras == nil || extras.Fetcher == nil || extras.Chat == nil || extras.Timeout != 7*time.Minute {
		t.Fatalf("extras = %+v", extras)
	}
	cfg.Proxy = "http://bad host\x7f"
	if _, err := w.extras(cfg, paths, nil); err == nil {
		t.Error("an unusable proxy was ignored")
	}
}

// The chat pictures come from the site, which must see the proxy and not us.
func TestChatPicturesUseTheProxy(t *testing.T) {
	var asked atomic.Value
	proxy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		asked.Store(r.URL.String())
		rw.Header().Set("Content-Type", "image/png")
		_, _ = rw.Write([]byte("picture"))
	}))
	t.Cleanup(proxy.Close)
	cfg := config.Default()
	cfg.Proxy = proxy.URL
	extras, err := (&wiring{}).extras(cfg, config.Paths{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, _, err := extras.Chat.AvatarFetcher.Fetch(t.Context(), "http://pictures.invalid/a.png")
	if err != nil || string(data) != "picture" || asked.Load() != "http://pictures.invalid/a.png" {
		t.Fatalf("picture = %q, %v; the proxy was asked for %v", data, err, asked.Load())
	}
}
