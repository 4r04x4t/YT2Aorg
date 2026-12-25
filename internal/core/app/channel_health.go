package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

// Whether a watched Twitch channel can be read at all
//
// A name with a typing error and a channel that was renamed look the same as one
// that is offline, and every stream of theirs is lost. So Twitch is asked once when
// a channel is added, and checks that fail are counted. There is no column for that:
// the count is stored next to the times of the daily lists.

// ErrTwitchUnknown reports a name that no Twitch channel has.
var ErrTwitchUnknown = fmt.Errorf("%w: Twitch knows no channel with this name", domain.ErrUnavailable)

// ChannelTrouble says why the last checks of a channel failed.
type ChannelTrouble string

// The reasons. A pause after a bot check is none: then nobody asks.
const (
	TroubleUnknown  ChannelTrouble = "unknown_channel"
	TroubleNoAnswer ChannelTrouble = "no_answer"
)

// ChannelHealth tells how the last checks of a channel went.
type ChannelHealth struct {
	// Trouble is empty when the last check succeeded, or when there was none.
	Trouble ChannelTrouble
	// Failures is how many checks failed since the last one that succeeded, and Since
	// when the first of them was.
	Failures int
	Since    time.Time
}

const (
	twitchFailuresKey = "twitch:failures:" // the reason follows
	twitchFailingKey  = "twitch:failing"
	// troubleTold is after how many failed checks in a row the user is told.
	troubleTold = 3
)

func troubles() []ChannelTrouble { return []ChannelTrouble{TroubleUnknown, TroubleNoAnswer} }

func troubleOf(err error) ChannelTrouble {
	if errors.Is(err, domain.ErrUnavailable) {
		return TroubleUnknown
	}
	return TroubleNoAnswer
}

// healthOf reads the stored state. A count is stored as a number of seconds,
// because the store holds only times.
func healthOf(checks map[string]time.Time) ChannelHealth {
	for _, trouble := range troubles() {
		if count := checks[twitchFailuresKey+string(trouble)]; !count.IsZero() && count.Unix() > 0 {
			return ChannelHealth{Trouble: trouble, Failures: int(count.Unix()), Since: checks[twitchFailingKey]}
		}
	}
	return ChannelHealth{}
}

// checkRecorder is the part of the channel store that keeps the state.
type checkRecorder interface {
	SetChannelBackfillCheck(ctx context.Context, channel domain.Channel, section string, next time.Time) error
}

// storeHealth replaces the stored state.
func storeHealth(ctx context.Context, store checkRecorder, channel domain.Channel, before, after ChannelHealth) error {
	var err error
	if before.Trouble != "" && before.Trouble != after.Trouble {
		err = store.SetChannelBackfillCheck(ctx, channel, twitchFailuresKey+string(before.Trouble), time.Unix(0, 0))
	}
	if after.Trouble == "" {
		return err
	}
	if !after.Since.Equal(before.Since) {
		err = errors.Join(err, store.SetChannelBackfillCheck(ctx, channel, twitchFailingKey, after.Since))
	}
	return errors.Join(err, store.SetChannelBackfillCheck(ctx, channel, twitchFailuresKey+string(after.Trouble), time.Unix(int64(after.Failures), 0)))
}

// failedAgain returns the state after another check that failed.
func (h ChannelHealth) failedAgain(trouble ChannelTrouble, now time.Time) ChannelHealth {
	if h.Failures == 0 || h.Since.IsZero() {
		h.Since = now
	}
	h.Trouble = trouble
	h.Failures++
	return h
}

// noteHealth stores how the list of the broadcasts could be read, and tells the
// user when that has failed several times in a row.
func (s *channelScan) noteHealth(ctx context.Context, listErr error) error {
	before, after := s.twitch.health, ChannelHealth{}
	switch {
	case ctx.Err() != nil, errors.Is(listErr, domain.ErrBotCheck), errors.Is(listErr, domain.ErrRouteDown), listErr == nil && before == after:
		return nil
	case listErr != nil:
		after = before.failedAgain(troubleOf(listErr), s.observer.now())
	}
	err := storeHealth(ctx, s.observer.Channels, s.channel, before, after)
	if errors.Is(err, domain.ErrChannelNotFound) {
		s.stop, s.gone = true, true
		return nil
	}
	s.twitch.health = after
	if after.Failures == troubleTold && s.observer.OnTrouble != nil {
		err = errors.Join(err, s.observer.OnTrouble(ctx, s.channel, after))
	}
	return err
}

// twitchChannelChecker is implemented by a resolver that can tell whether a Twitch
// channel exists: domain.ErrUnavailable means that it does not.
type twitchChannelChecker interface {
	CheckChannel(ctx context.Context, login string, opts domain.FetchOptions) error
}

// addTwitch registers a Twitch channel. Its name is its identity. Twitch is asked
// whether there is one with that name; without an answer the channel is added, and
// its state says so. A link to one section selects that section.
func (m *ChannelManager) addTwitch(ctx context.Context, input ChannelAdd, target links.TwitchTarget) (domain.Channel, error) {
	channel, err := m.twitchChannel(input, target)
	if err != nil {
		return domain.Channel{}, err
	}
	var asked error
	if checker, ok := m.Resolver.(twitchChannelChecker); ok {
		if _, err := m.Channels.GetChannel(ctx, channel.ID); errors.Is(err, domain.ErrChannelNotFound) {
			if asked = pausedSite(ctx, m.Channels, target.Canonical, m.now()); asked == nil {
				asked = checker.CheckChannel(ctx, target.Login, m.Fetch)
			}
		}
	}
	switch {
	case errors.Is(asked, domain.ErrUnavailable):
		return domain.Channel{}, fmt.Errorf("%w (%s)", ErrTwitchUnknown, target.Login)
	case ctx.Err() != nil:
		return domain.Channel{}, ctx.Err()
	}
	stored, err := m.create(ctx, channel)
	if err != nil || asked == nil {
		return stored, err
	}
	health := ChannelHealth{}.failedAgain(TroubleNoAnswer, m.now())
	if err := storeHealth(ctx, m.channelStore(), stored, ChannelHealth{}, health); err != nil {
		return stored, fmt.Errorf("the channel is added, but not its state: %w", err)
	}
	return stored, nil
}
