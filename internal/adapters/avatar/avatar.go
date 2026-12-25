// Package avatar downloads only bounded image avatars referenced by public
// live chat data.
package avatar

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const defaultMaxBytes = 2 << 20

// Fetcher downloads one image without crossing its original host on
// redirects.
type Fetcher struct {
	http     *http.Client
	maxBytes int64
}

// Option configures a Fetcher.
type Option func(*Fetcher)

// WithTransport sends the requests through transport, for example one that uses
// a proxy. nil keeps the default.
func WithTransport(transport http.RoundTripper) Option {
	return func(f *Fetcher) {
		if transport != nil {
			f.http.Transport = transport
		}
	}
}

// New returns an avatar fetcher with a per-image byte cap.
func New(maxBytes int64, options ...Option) *Fetcher {
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}
	fetcher := &Fetcher{
		maxBytes: maxBytes,
		http: &http.Client{
			Timeout:   15 * time.Second,
			Transport: http.DefaultTransport,
		},
	}
	for _, option := range options {
		option(fetcher)
	}
	return fetcher
}

// Fetch implements ports.ChatAvatarFetcher.
func (f *Fetcher) Fetch(ctx context.Context, raw string) ([]byte, string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return nil, "", errors.New("invalid avatar URL")
	}
	client := *f.http
	originalHost := parsed.Host
	client.CheckRedirect = func(request *http.Request, _ []*http.Request) error {
		if request.URL.Host != originalHost {
			return errors.New("avatar redirect changed host")
		}
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("create avatar request: %w", err)
	}
	request.Header.Set("User-Agent", "YT2Aorg/Avatar")
	response, err := client.Do(request)
	if err != nil {
		return nil, "", fmt.Errorf("fetch avatar: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, "", fmt.Errorf("fetch avatar: HTTP status %d", response.StatusCode)
	}
	contentType := strings.ToLower(strings.TrimSpace(strings.Split(response.Header.Get("Content-Type"), ";")[0]))
	if !strings.HasPrefix(contentType, "image/") {
		return nil, "", errors.New("avatar response is not an image")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, f.maxBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read avatar: %w", err)
	}
	if int64(len(data)) > f.maxBytes {
		return nil, "", errors.New("avatar response is too large")
	}
	return data, contentType, nil
}

var _ ports.ChatAvatarFetcher = (*Fetcher)(nil)
