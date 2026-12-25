package bot

import (
	"context"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// defaultListingNotice is how long a channel may be read before the chat is told that
// this takes a while.
const defaultListingNotice = 5 * time.Second

// announceListing tells the chat that a channel is being read when that takes a while.
// The returned function ends this and returns the message, or 0, so that the result can
// take its place.
func (b *Bot) announceListing(ctx context.Context, chatID int64, lang string, target links.Target) (end func() int64) {
	if !app.IsListing(target) {
		return func() int64 { return 0 }
	}
	ctx, cancel := context.WithCancel(ctx)
	message := make(chan int64, 1)
	go func() {
		timer := time.NewTimer(b.listingNotice)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			message <- 0
		case <-timer.C:
			// The end must not lose the number of a message that is on its way.
			sendCtx, done := context.WithTimeout(context.WithoutCancel(ctx), stopMessageTimeout)
			defer done()
			id, err := b.client.Send(sendCtx, chatID, ports.TelegramMessage{Text: b.t(lang, "bot.listing")})
			if err != nil {
				id = 0
			}
			message <- id
		}
	}()
	return func() int64 {
		cancel()
		return <-message
	}
}
