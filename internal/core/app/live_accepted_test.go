package app

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
)

// The description files of a recording: the first is accepted and not listed yet,
// the second meets an outage until the client gives up once. The first one must not
// be sent a second time.
func TestAnAcceptedSideFileIsNotSentAgainAfterALaterOneFailed(t *testing.T) {
	t.Parallel()
	b, _ := newDetailsBench(t, detailsAnswer{info: livePageOf(t, "End", "public", "was_live"), picture: "end"})
	b.recorder.plays(segments("one"))
	policy := iarchive.DefaultRetryPolicy()
	f := &probeIA{}
	fails := policy.MaxAttempts
	first := ""
	f.refuse = func(w http.ResponseWriter, name string) bool {
		if filepath.Ext(name) == ".mkv" {
			return false
		}
		if first == "" || name == first {
			first = name
			w.WriteHeader(http.StatusOK)
			return true
		}
		if fails > 0 {
			fails--
			w.WriteHeader(http.StatusInternalServerError)
			return true
		}
		return false
	}
	client := probeClient(t, f, policy)
	adjust := b.adjust
	b.adjust = func(a *LiveArchiver) { adjust(a); a.Archive = client }
	b.run(Options{})

	count := 0
	for _, put := range f.sent() {
		if filepath.Base(put) == first {
			count++
		}
	}
	if first == "" || fails > 0 || count != 1 {
		t.Errorf("%q was sent %d times (%d failures left): %v", first, count, fails, f.sent())
	}
}
