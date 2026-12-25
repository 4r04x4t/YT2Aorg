package wire

import (
	"github.com/4r04x4t/YT2Aorg/internal/adapters/avatar"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/twitchchat"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

// extras returns the pipeline for comments and chat replays. What a video really
// gets depends on the options of its job. Live recordings use the same chat
// processor. The chat pictures and the chat of Twitch are fetched through the
// configured proxy or a route, like everything else from the site.
func (w *wiring) extras(cfg config.Config, paths config.Paths, fetcher ports.ExtrasFetcher) (*app.ExtrasPipeline, error) {
	transport, err := w.siteTransport(cfg, paths, route.TransportOptions{})
	if err != nil {
		return nil, err
	}
	return &app.ExtrasPipeline{
		Fetcher: withTwitchChat(fetcher, twitchchat.Options{Transport: transport}),
		Chat:    &livechat.Processor{AvatarFetcher: avatar.New(0, avatar.WithTransport(transport))},
		Timeout: cfg.ExtrasTimeout.Std(),
		Now:     w.sys.Now,
	}, nil
}
