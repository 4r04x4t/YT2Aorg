package wire

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
)

// A wait for the archive can take hours, so it must be visible in the log.
func TestArchiveWaitIsLoggedAsAWarning(t *testing.T) {
	var logs bytes.Buffer
	notice := logArchiveWait(slog.New(slog.NewTextHandler(&logs, nil)))
	notice(iarchive.BusyNotice{
		Method: "PUT", URL: "https://s3.us.archive.org/item/a.webm", Status: 503, Code: "SlowDown", Reason: "queue is full",
		Wait: 9*time.Minute + 300*time.Millisecond, Waited: time.Hour, Patience: 24 * time.Hour, Try: 7,
	})
	for _, want := range []string{
		"level=WARN", "url=https://s3.us.archive.org/item/a.webm", "status=503", "code=SlowDown", `reason="queue is full"`,
		"try=7", "wait=9m0s", "waited=1h0m0s", "patience=24h0m0s",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %q: %s", want, logs.String())
		}
	}
}
