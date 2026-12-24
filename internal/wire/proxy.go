package wire

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/rss"
	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// feedTimeout bounds one request for a channel feed.
const feedTimeout = 30 * time.Second

// proxyTransport returns the HTTP transport for requests that YT2Aorg makes to
// video sites itself, beside yt-dlp. Go supports the same proxy kinds as the
// configuration: http, https, socks5 and socks5h.
func proxyTransport(proxy string) (*http.Transport, error) {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("the default HTTP transport was replaced")
	}
	transport := base.Clone()
	if proxy != "" {
		address, err := url.Parse(proxy)
		if err != nil {
			return nil, errors.New("proxy is not a valid address") // err would show its password
		}
		transport.Proxy = http.ProxyURL(address)
	}
	return transport, nil
}

// channelFeed returns the reader of YouTube's channel feeds.
func channelFeed(cfg config.Config) (*rss.Client, error) {
	transport, err := proxyTransport(cfg.Proxy)
	if err != nil {
		return nil, err
	}
	return rss.New("https://www.youtube.com",
		rss.WithHTTPClient(&http.Client{Timeout: feedTimeout, Transport: transport})), nil
}
