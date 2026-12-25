// Package rss implements conditional YouTube Atom feed polling.
package rss

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	maxFeedBytes = 2 << 20
	shortsURL    = "https://www.youtube.com/shorts/"
)

// ErrFeedTooLarge reports a feed body above the defensive byte bound.
var ErrFeedTooLarge = errors.New("channel feed is too large")

var errFeedRedirect = errors.New("channel feed redirect leaves its original origin")

// Client fetches Atom feeds with conditional GET headers.
type Client struct {
	base string
	http *http.Client
}

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient replaces the HTTP client, mainly for an isolated server in
// tests or a custom timeout and transport in production.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) { c.http = client }
}

// New returns a feed client rooted at baseURL. Production wiring uses
// https://www.youtube.com.
func New(baseURL string, options ...Option) *Client {
	client := &Client{
		base: strings.TrimRight(baseURL, "/"),
		http: &http.Client{Timeout: 30 * time.Second},
	}
	for _, option := range options {
		option(client)
	}
	if client.http == nil {
		client.http = &http.Client{Timeout: 30 * time.Second}
	}
	return client
}

// Fetch implements ports.ChannelFeed.
func (c *Client) Fetch(
	ctx context.Context,
	channel domain.Channel,
	etag, lastModified string,
) (ports.ChannelFeedResult, error) {
	endpoint, err := c.endpoint(channel.ID)
	if err != nil {
		return ports.ChannelFeedResult{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ports.ChannelFeedResult{}, fmt.Errorf("create channel feed request: %w", err)
	}
	request.Header.Set("Accept", "application/atom+xml, application/xml;q=0.9")
	if etag != "" {
		request.Header.Set("If-None-Match", etag)
	}
	if lastModified != "" {
		request.Header.Set("If-Modified-Since", lastModified)
	}
	client := c.redirectRestrictedClient()
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(err, errFeedRedirect) {
			return ports.ChannelFeedResult{}, fmt.Errorf("fetch channel feed: %w", errFeedRedirect)
		}
		return ports.ChannelFeedResult{}, fmt.Errorf("fetch channel feed: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	result := ports.ChannelFeedResult{
		ETag:         response.Header.Get("ETag"),
		LastModified: response.Header.Get("Last-Modified"),
	}
	if response.StatusCode == http.StatusNotModified {
		if result.ETag == "" {
			result.ETag = etag
		}
		if result.LastModified == "" {
			result.LastModified = lastModified
		}
		result.NotModified = true
		return result, nil
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return ports.ChannelFeedResult{}, fmt.Errorf(
			"fetch channel feed: %w: HTTP status %d", domain.ErrRateLimited, response.StatusCode)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return ports.ChannelFeedResult{}, fmt.Errorf(
			"fetch channel feed: HTTP status %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxFeedBytes+1))
	if err != nil {
		return ports.ChannelFeedResult{}, fmt.Errorf("read channel feed: %w", err)
	}
	if len(data) > maxFeedBytes {
		return ports.ChannelFeedResult{}, ErrFeedTooLarge
	}
	result.Title = feedTitle(data)
	result.Items, err = parseFeed(data)
	return result, err
}

func (c *Client) redirectRestrictedClient() http.Client {
	client := *c.http
	previousRedirect := client.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if next.URL.User != nil || len(via) == 0 ||
			next.URL.Scheme != via[0].URL.Scheme || next.URL.Host != via[0].URL.Host {
			return errFeedRedirect
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 channel feed redirects")
		}
		if previousRedirect != nil {
			return previousRedirect(next, via)
		}
		return nil
	}
	return client
}

func (c *Client) endpoint(channelID string) (string, error) {
	if !validChannelID(channelID) {
		return "", fmt.Errorf("%w: invalid YouTube channel ID", domain.ErrUnsupportedURL)
	}
	parsed, err := url.Parse(c.base)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid channel feed base URL")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/feeds/videos.xml"
	query := parsed.Query()
	query.Set("channel_id", channelID)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

type atomFeed struct {
	Entries []atomEntry `xml:"entry"`
}

type atomEntry struct {
	VideoID   string     `xml:"videoId"`
	Title     string     `xml:"title"`
	Published string     `xml:"published"`
	Updated   string     `xml:"updated"`
	Links     []atomLink `xml:"link"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
}

// feedTitle is what the channel calls itself, or "" when the feed cannot be
// read; parseFeed reports why.
func feedTitle(data []byte) string {
	var feed struct {
		Title string `xml:"title"`
	}
	if err := xml.Unmarshal(data, &feed); err != nil {
		return ""
	}
	return feed.Title
}

func parseFeed(data []byte) ([]ports.ChannelFeedItem, error) {
	var feed atomFeed
	if err := xml.Unmarshal(data, &feed); err != nil {
		return nil, fmt.Errorf("parse channel feed: %w", err)
	}
	items := make([]ports.ChannelFeedItem, 0, len(feed.Entries))
	for _, entry := range feed.Entries {
		published, err := parseAtomTime(entry.Published)
		if err != nil {
			return nil, fmt.Errorf("parse channel feed published time: %w", err)
		}
		updated, err := optionalAtomTime(entry.Updated)
		if err != nil {
			return nil, fmt.Errorf("parse channel feed updated time: %w", err)
		}
		link := ""
		for _, candidate := range entry.Links {
			if candidate.Rel == "" || candidate.Rel == "alternate" {
				link = candidate.Href
				break
			}
		}
		if entry.VideoID == "" || link == "" {
			return nil, errors.New("parse channel feed: entry lacks video ID or URL")
		}
		target, err := links.Parse(entry.VideoID)
		if err != nil || target.Kind != links.KindVideo || target.VideoID != entry.VideoID {
			return nil, errors.New("parse channel feed: invalid video ID")
		}
		// The address is built from the checked ID. Only its form is taken from
		// the feed, because nothing else there tells a Short from a video.
		address := target.Canonical
		if strings.HasPrefix(link, shortsURL) {
			address = shortsURL + target.VideoID
		}
		items = append(items, ports.ChannelFeedItem{
			ID: target.VideoID, URL: address, Title: entry.Title,
			PublishedAt: published, UpdatedAt: updated,
		})
	}
	return items, nil
}

func optionalAtomTime(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	return parseAtomTime(raw)
}

func parseAtomTime(raw string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, raw)
}

func validChannelID(id string) bool {
	target, err := links.Parse("https://www.youtube.com/channel/" + id)
	return err == nil && target.Kind == links.KindChannel && target.ChannelID == id
}

var _ ports.ChannelFeed = (*Client)(nil)
