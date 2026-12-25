package app

import (
	"context"
	"math/rand/v2"
	"time"
)

// RandomPause returns a Pause function that waits a random duration between
// minimum and maximum, or returns early when ctx is cancelled.
func RandomPause(minimum, maximum time.Duration) func(context.Context) error {
	return TellingPause(minimum, maximum, nil)
}

// AnnouncedPause is RandomPause that tells through OnEvent how long it takes. With a
// careful rate limit that is minutes, in which nothing else is printed.
func (a *Archiver) AnnouncedPause(minimum, maximum time.Duration) func(context.Context) error {
	return TellingPause(minimum, maximum, func(wait time.Duration) {
		a.announce(Options{}, Event{Kind: EventPausing, Wait: wait})
	})
}

// shownPause is the shortest pause that is worth a line.
const shownPause = time.Second

// TellingPause is RandomPause that tells announce, when it is set, how long it takes.
func TellingPause(minimum, maximum time.Duration, announce func(time.Duration)) func(context.Context) error {
	return func(ctx context.Context) error {
		d := minimum
		if maximum > minimum {
			d += rand.N(maximum - minimum) // #nosec G404 -- jitter, not security
		}
		if announce != nil && d >= shownPause {
			announce(d)
		}
		if d <= 0 {
			return ctx.Err()
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
}
