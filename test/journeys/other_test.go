//go:build journeys && !linux

// Package journeys needs Linux namespaces. See README.md.
package journeys

import "testing"

func TestJourneys(t *testing.T) {
	const reason = "they need Linux, whose namespaces isolate the network"
	if err := refuseHiddenSkip(reason); err != nil {
		t.Fatal(err)
	}
	t.Skip("no journey can run here: " + reason)
}
