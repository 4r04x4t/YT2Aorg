package iarchive

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Whoever started an upload learns of every wait for the busy archive, and how long it is.
func TestTheUploaderLearnsOfEveryWait(t *testing.T) {
	const refusals = 3
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	fake := newFakeIA(t)
	refuseFile(fake, ".webm", refusals, s3Error(http.StatusTooManyRequests, "SlowDown", "busy"))
	client, slept := newTestClient(t, fake, WithRetry(patient(time.Hour)))
	var told []time.Duration
	ctx := ports.WithArchiveWait(t.Context(), func(wait time.Duration) { told = append(told, wait) })
	if err := client.Upload(ctx, item); err != nil {
		t.Fatal(err)
	}
	if waits := slept.all(); len(told) != refusals || !slices.Equal(told, waits) {
		t.Errorf("told %v, waited %v", told, waits)
	}
}
