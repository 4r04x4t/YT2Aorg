package app

import (
	"context"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// channelNamer is implemented by a store that keeps the names of channels.
type channelNamer interface {
	NameChannel(ctx context.Context, channel domain.Channel, name string) error
}

// rename keeps the name that the feed of the channel tells. Without it, a list
// of channels would only show their technical IDs.
func (s *channelScan) rename(ctx context.Context, title string) error {
	name := CleanTitle(title)
	store, ok := s.observer.Channels.(channelNamer)
	if !ok || name == "" || name == s.channel.Options.Name {
		return nil
	}
	if err := store.NameChannel(ctx, s.channel, name); err != nil {
		return err
	}
	s.channel.Options.Name = name
	return nil
}

// channelName is what the look at one of its videos told about a channel. The
// handle that the user typed is better than nothing.
func channelName(info domain.Info, handle string) string {
	for _, name := range []string{info.Channel, info.Uploader} {
		if name = CleanTitle(name); name != "" {
			return name
		}
	}
	if handle != "" {
		return "@" + handle
	}
	return ""
}
