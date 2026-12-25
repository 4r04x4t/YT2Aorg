package cli

import (
	"testing"
	"time"
)

// The tests compare printed times, which follow the clock of the computer.
func init() { time.Local = time.UTC }

func TestTimesFollowTheClockOfTheComputer(t *testing.T) {
	at := time.Date(2026, 12, 24, 7, 32, 16, 0, time.UTC)
	if got := formatJobTime(at); got != "2026-12-24 07:32 UTC" {
		t.Errorf("in UTC: %q", got)
	}
	if got := inZone(at, time.FixedZone("CET", 3600)); got != "2026-12-24 08:32 CET" {
		t.Errorf("in Budapest: %q", got)
	}
	if got := formatJobTime(time.Time{}); got != "-" {
		t.Errorf("no time: %q", got)
	}
}
