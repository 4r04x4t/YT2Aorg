package wire

import (
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

func TestDispatchersPauseBySite(t *testing.T) {
	cfg := config.Default()
	cfg.RateLimit.Sites = map[string]config.SitePause{"www.twitch.tv": {SleepMax: config.Duration(time.Nanosecond)}}
	pacer := &app.SitePacer{}
	if _, err := newDispatchers(cfg, dispatcherParts{pacer: pacer}); err != nil {
		t.Fatal(err)
	}
	pause := pacer.Pauses["twitch.tv"]
	if len(pacer.Pauses) != 1 || pause == nil {
		t.Fatalf("pauses = %v, want one for twitch.tv", pacer.Pauses)
	}
	if err := pause(t.Context()); err != nil {
		t.Error(err)
	}
}
