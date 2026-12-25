package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func (w *twitchWatch) states() ChannelVideoStates {
	w.t.Helper()
	states, err := (&ChannelManager{Channels: w.store, Now: w.observer.Now}).VideoStates(w.t.Context(), "twitch-"+watchedLogin)
	if err != nil {
		w.t.Fatal(err)
	}
	return states
}

// A channel that was renamed must not look healthy: every stream of it is lost.
func TestFailedChecksOfAChannelAreShownAndTold(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{})
	var told []ChannelHealth
	w.observer.OnTrouble = func(_ context.Context, channel domain.Channel, health ChannelHealth) error {
		if channel.ChatID != 9 {
			t.Errorf("channel %+v", channel)
		}
		told = append(told, health)
		return nil
	}
	w.check(0)
	if health := w.states().Health; health != (ChannelHealth{}) {
		t.Errorf("a channel without videos: %+v", health)
	}
	w.now = w.now.Add(quarter)
	began := w.now
	w.site.failing[watchedTwitch] = fmt.Errorf("list: %w", domain.ErrUnavailable)
	fail := func(times int) {
		for range times {
			if _, err := w.observer.Scan(t.Context()); err == nil {
				t.Fatal("no error")
			}
			w.now = w.now.Add(quarter)
		}
	}
	fail(2)
	if want := (ChannelHealth{Trouble: TroubleUnknown, Failures: 2, Since: began}); w.states().Health != want || len(told) != 0 {
		t.Errorf("after two failures: %+v, told %v", w.states().Health, told)
	}
	fail(3)
	if len(told) != 1 || told[0].Failures != 3 || w.states().Health.Failures != 5 {
		t.Errorf("told %v, state %+v; want one message after the third failure", told, w.states().Health)
	}
	w.site.failing[watchedTwitch] = errors.New("connection refused")
	fail(1)
	if want := (ChannelHealth{Trouble: TroubleNoAnswer, Failures: 6, Since: began}); w.states().Health != want {
		t.Errorf("another reason: %+v", w.states().Health)
	}
	delete(w.site.failing, watchedTwitch)
	w.check(0)
	if health := w.states().Health; health != (ChannelHealth{}) {
		t.Errorf("Twitch answers again: %+v", health)
	}
	w.site.failing[watchedTwitch] = domain.ErrUnavailable
	w.now = w.now.Add(quarter)
	again := w.now
	fail(1)
	if want := (ChannelHealth{Trouble: TroubleUnknown, Failures: 1, Since: again}); w.states().Health != want {
		t.Errorf("a new series: %+v", w.states().Health)
	}
}

// knowingResolver answers whether a channel exists.
type knowingResolver struct {
	ports.Resolver
	err   error
	asked []string
}

func (r *knowingResolver) CheckChannel(_ context.Context, login string, _ domain.FetchOptions) error {
	r.asked = append(r.asked, login)
	return r.err
}

func TestAddAsksTwitchForTheChannel(t *testing.T) {
	t.Parallel()

	resolver := &knowingResolver{err: domain.ErrUnavailable}
	manager := ChannelManager{Channels: openDispatchStore(t, time.Now), Resolver: resolver}
	add := func() (domain.Channel, error) {
		return manager.Add(t.Context(), ChannelAdd{URL: watchedTwitch, Collection: "x", Auto: true})
	}
	if _, err := add(); !errors.Is(err, ErrTwitchUnknown) || !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("unknown: %v", err)
	}
	if _, err := manager.Get(t.Context(), "twitch-"+watchedLogin); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Errorf("an unknown channel was added: %v", err)
	}
	resolver.err = errors.New("connection refused")
	channel, err := add()
	if err != nil {
		t.Fatal(err)
	}
	if states, err := manager.VideoStates(t.Context(), channel.ID); err != nil || states.Health.Trouble != TroubleNoAnswer || states.Health.Failures != 1 {
		t.Errorf("no answer: %+v, %v", states.Health, err)
	}
	if _, err := add(); !errors.Is(err, ports.ErrChannelExists) || !slices.Equal(resolver.asked, []string{watchedLogin, watchedLogin}) {
		t.Errorf("again: %v after %v", err, resolver.asked)
	}
}

// The list of the channels says that a stream was noticed, although its job only
// waits for the end.
func TestRunningStreamIsCounted(t *testing.T) {
	t.Parallel()

	w := newTwitchWatch(t, domain.ChannelOptions{})
	started := w.now.Add(-time.Hour)
	entry := listedBroadcast(2000, "", time.Time{})
	entry.Running = true
	info := pastBroadcast(2000, "900001", started)
	info.LiveStatus, info.IsLive, info.KeptBySite = "is_live", true, true
	w.site.lists["broadcasts"], w.site.videos[broadcastURL(2000)] = []ports.Entry{entry}, info
	w.check(0)
	w.wantJobs("video/queued " + broadcastURL(2000))
	for range 5 {
		if streams := w.states().Streams; streams != 1 {
			t.Fatalf("%d streams at %s", streams, w.now)
		}
		if asked := w.check(quarter); len(asked)+len(w.site.searched) > 0 {
			t.Errorf("a waiting job costs questions about %v and %v", asked, w.site.searched)
		}
	}
	w.finish(broadcastURL(2000), domain.JobDone, "")
	w.check(quarter)
	if states := w.states(); states.Streams != 0 {
		t.Errorf("after the end: %+v", states)
	}
	w.wantState("v2000", "public")
	w.wantJobs("video/done " + broadcastURL(2000))
}

// Twitch keeps the broadcasts of a channel for one of three times.
func TestNextDeletionNamesBothDays(t *testing.T) {
	t.Parallel()

	for age, want := range map[int][2]int{10: {14, 60}, 20: {60, 60}} {
		w := newTwitchWatch(t, domain.ChannelOptions{})
		started := w.now.Add(-time.Duration(age) * 24 * time.Hour)
		w.broadcast(1000, "900000", started)
		w.check(0)
		states := w.states()
		from, to := started.AddDate(0, 0, want[0]), started.AddDate(0, 0, want[1])
		if !states.NextDeletionFrom.Equal(from) || !states.NextDeletion.Equal(to) {
			t.Errorf("%d days: between %s and %s, want %s and %s", age, states.NextDeletionFrom, states.NextDeletion, from, to)
		}
	}
}
