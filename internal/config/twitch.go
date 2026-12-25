package config

import "fmt"

// Ways to archive a Twitch stream that is running now.
const (
	// TwitchPastBroadcast waits for the end and archives the past broadcast, which
	// Twitch keeps from the beginning of the stream. A stream of which Twitch keeps
	// none is recorded.
	TwitchPastBroadcast = "past-broadcast"
	// TwitchRecord records every stream while it runs, through the past broadcast
	// when there is one.
	TwitchRecord = "record"
)

// Twitch configures what is special about Twitch.
type Twitch struct {
	// Live is TwitchPastBroadcast (default) or TwitchRecord.
	Live string `yaml:"live"`
}

func (t Twitch) validate() error {
	if t.Live != TwitchPastBroadcast && t.Live != TwitchRecord {
		return fmt.Errorf("%w: twitch.live must be %s or %s", ErrInvalid, TwitchPastBroadcast, TwitchRecord)
	}
	return nil
}
