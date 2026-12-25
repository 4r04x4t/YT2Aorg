package app

import (
	"context"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// A server that is stopped in the middle of a video goes on with that video, not
// with those that waited behind it. Twitch deletes the oldest broadcast first.
func TestStoppedJobKeepsItsPlace(t *testing.T) {
	const first, second = "https://www.twitch.tv/videos/2900000001", "https://www.twitch.tv/videos/2900000002"
	for name, due := range map[string]func(now time.Time, place int) time.Time{
		"past broadcasts, due since they began": func(now time.Time, place int) time.Time { return now.AddDate(0, 0, 10*place-50) },
		"videos in the order of their arrival":  func(time.Time, int) time.Time { return time.Time{} },
	} {
		t.Run(name, func(t *testing.T) {
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			for place, url := range []string{first, second} {
				mustDispatchEnqueue(t, store, domain.Job{URL: url, NotBefore: due(clock.now(), place)})
				clock.advance(time.Second)
			}
			ctx, stop := context.WithCancel(t.Context())
			var asked []string
			d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 3, Now: clock.now,
				RunnerFactory: runnerFactory(func(ctx context.Context, url string) (Report, error) {
					if asked = append(asked, url); len(asked) == 1 {
						stop()
						return Report{}, ctx.Err()
					}
					return Report{Results: []Result{{URL: url, Status: StatusDone}}}, nil
				})}
			for _, ctx := range []context.Context{ctx, t.Context(), t.Context()} {
				clock.advance(time.Minute)
				if handled, err := d.DispatchNext(ctx); !handled || err != nil {
					t.Fatalf("handled %t, %v", handled, err)
				}
			}
			if len(asked) != 3 || asked[0] != first || asked[1] != first || asked[2] != second {
				t.Errorf("worked on %v", asked)
			}
		})
	}
}
