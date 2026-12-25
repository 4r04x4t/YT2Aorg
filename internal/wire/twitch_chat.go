package wire

import (
	"context"
	"errors"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/twitchchat"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// siteExtras asks Twitch itself for the chat of its videos, which yt-dlp cannot
// fetch, and leaves everything else to yt-dlp.
type siteExtras struct {
	ports.ExtrasFetcher
	twitch *twitchchat.Fetcher
}

func withTwitchChat(fetcher ports.ExtrasFetcher, options twitchchat.Options) ports.ExtrasFetcher {
	return siteExtras{ExtrasFetcher: fetcher, twitch: twitchchat.New(options)}
}

// UseSessions sets where Twitch's logins come from. yt-dlp gets them as a resolver.
func (s siteExtras) UseSessions(files ports.SessionFiles) { s.twitch.UseSessions(files) }

// ChatReplay implements ports.ExtrasFetcher.
func (s siteExtras) ChatReplay(ctx context.Context, request ports.ChatReplayRequest) (string, error) {
	if !twitchchat.Handles(request.Info) {
		return s.ExtrasFetcher.ChatReplay(ctx, request)
	}
	path, err := s.twitch.ChatReplay(ctx, request)
	return path, twitchChatError(err)
}

// chatError is an error of the chat adapter with the meaning it has for the core.
type chatError struct {
	error
	meaning error
}

func (e chatError) Unwrap() []error { return []error{e.meaning, e.error} }

func twitchChatError(err error) error {
	for _, known := range []struct{ from, to error }{
		{twitchchat.ErrGone, app.ErrChatGone},
		{twitchchat.ErrRefused, app.ErrChatRefused},
		{twitchchat.ErrGap, app.ErrChatGap},
		{twitchchat.ErrBusy, app.ErrChatBusy},
	} {
		if errors.Is(err, known.from) {
			return chatError{err, known.to}
		}
	}
	return err
}
