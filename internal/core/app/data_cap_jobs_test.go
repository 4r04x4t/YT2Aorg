package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// monthlyCap is a data cap with this much left.
type monthlyCap struct {
	ports.DataBudget
	left    int64
	limited bool
	err     error
}

func (b monthlyCap) Remaining(context.Context) (int64, bool, error) { return b.left, b.limited, b.err }

// After the user raised the cap, the jobs that it held back run at once: as many
// as fit, the oldest first. The others would only ask their site again to be
// told to wait.
func TestRaisedDataCapWakesTheJobsThatFit(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	period := now.AddDate(0, 0, 9)
	for name, tt := range map[string]struct {
		budget ports.DataBudget
		want   []string
	}{
		"nothing changed":  {monthlyCap{left: 50, limited: true}, nil},
		"cap used up":      {monthlyCap{left: 0, limited: true}, nil},
		"room for one":     {monthlyCap{left: 130, limited: true}, []string{"known"}},
		"room for several": {monthlyCap{left: 400, limited: true}, []string{"known", "uploaded", "unknown size"}},
		"room for a later": {monthlyCap{left: 90, limited: true}, []string{"unknown size"}},
		"cap removed":      {nil, []string{"known", "uploaded", "unknown size", "no numbers"}},
		"no limit":         {monthlyCap{}, []string{"known", "uploaded", "unknown size", "no numbers"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			clock := newTestClock()
			clock.time = now
			store := openDispatchStore(t, clock.now)
			wait := func(url, kind, message string) {
				mustDispatchEnqueue(t, store, domain.Job{URL: url})
				job, ok, err := store.Lease(t.Context(), "worker", time.Minute)
				if err != nil || !ok {
					t.Fatalf("lease %s: %t %v", url, ok, err)
				}
				job.ErrorKind, job.ErrorMessage = kind, message
				if err := store.Defer(t.Context(), job, period); err != nil {
					t.Fatal(err)
				}
				clock.advance(time.Second)
			}
			wait("known", "data_cap", "data cap reached: need 120 bytes, 50 left")
			// Its download is gone, so it needs the same again before the upload.
			wait("uploaded", "data_cap", "data cap reached: upload needs 100 bytes")
			wait("unknown size", "data_cap", "data cap reached: the video's size is unknown, 50 bytes left")
			wait("no numbers", "data_cap", "data cap reached")
			wait("other site", "bot_check", "site requests are paused")

			woken, err := WakeDataCapJobs(t.Context(), store, tt.budget, clock.now())
			if err != nil || woken != len(tt.want) {
				t.Errorf("woken = %d, err = %v, want %d", woken, err, len(tt.want))
			}
			var ready []string
			for {
				job, ok, err := store.Lease(t.Context(), "worker", time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				if !ok {
					break
				}
				ready = append(ready, job.URL)
			}
			slices.Sort(ready)
			want := slices.Sorted(slices.Values(tt.want))
			if !slices.Equal(ready, want) {
				t.Errorf("jobs that run now = %v, want %v", ready, want)
			}
		})
	}
}

func TestWakeDataCapJobsReportsTrouble(t *testing.T) {
	t.Parallel()

	broken := errors.New("usage.json is broken")
	store := openDispatchStore(t, time.Now)
	if _, err := WakeDataCapJobs(t.Context(), store, monthlyCap{err: broken}, time.Now()); !errors.Is(err, broken) {
		t.Errorf("err = %v, want %v", err, broken)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := WakeDataCapJobs(t.Context(), store, nil, time.Now()); err == nil {
		t.Error("a closed store gives no error")
	}
}
