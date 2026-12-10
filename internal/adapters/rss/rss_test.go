package rss

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const atomFixture = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom" xmlns:yt="http://www.youtube.com/xml/schemas/2015">
  <title>Invented channel</title>
  <entry>
    <yt:videoId>video-one</yt:videoId>
    <yt:channelId>UC0000000000000000000001</yt:channelId>
    <title>First &amp; Public</title>
    <link rel="alternate" href="https://www.youtube.com/watch?v=video-one"/>
    <published>2026-12-10T10:00:00+00:00</published>
    <updated>2026-12-10T10:30:00+00:00</updated>
  </entry>
  <entry>
    <yt:videoId>video-two</yt:videoId>
    <title>Second</title>
    <link rel="alternate" href="https://www.youtube.com/watch?v=video-two"/>
    <published>2026-12-10T09:00:00Z</published>
  </entry>
</feed>`

func TestClientFetchesAndConditionallyCachesFeed(t *testing.T) {
	t.Parallel()

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		serveAtomFeed(t, w, r)
	}))
	t.Cleanup(server.Close)
	client := New(server.URL, WithHTTPClient(server.Client()))
	channel := domain.Channel{ID: "UC0000000000000000000001"}

	result, err := client.Fetch(t.Context(), channel, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if result.NotModified || len(result.Items) != 2 || result.ETag != `"feed-1"` {
		t.Fatalf("result = %+v", result)
	}
	first := result.Items[0]
	requireFirstFeedItem(t, first)
	result, err = client.Fetch(t.Context(), channel, result.ETag, result.LastModified)
	if err != nil {
		t.Fatal(err)
	}
	if !result.NotModified || len(result.Items) != 0 || requests.Load() != 2 {
		t.Fatalf("cached result = %+v requests %d", result, requests.Load())
	}
}

func TestClientRejectsInvalidChannelsAndBadResponses(t *testing.T) {
	t.Parallel()

	client := New("https://example.test")
	if _, err := client.Fetch(t.Context(), domain.Channel{ID: "bad"}, "", ""); err == nil {
		t.Fatal("invalid channel accepted")
	}

	tests := []struct {
		name string
		body string
		code int
	}{
		{name: "status", code: http.StatusBadGateway, body: "upstream"},
		{name: "malformed", code: http.StatusOK, body: "<feed>"},
		{name: "bad time", code: http.StatusOK, body: strings.Replace(atomFixture, "2026-12-10T10:00:00+00:00", "later", 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.code)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(server.Close)
			client := New(server.URL, WithHTTPClient(server.Client()))
			_, err := client.Fetch(context.Background(), domain.Channel{
				ID: "UC0000000000000000000001",
			}, "", "")
			if err == nil {
				t.Fatal("bad response accepted")
			}
		})
	}

	large := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxFeedBytes+1)))
	}))
	t.Cleanup(large.Close)
	client = New(large.URL, WithHTTPClient(large.Client()))
	_, err := client.Fetch(t.Context(), domain.Channel{ID: "UC0000000000000000000001"}, "", "")
	if !errors.Is(err, ErrFeedTooLarge) {
		t.Fatalf("large feed = %v", err)
	}
}

func TestClientRespectsCancellation(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	client := New(server.URL, WithHTTPClient(server.Client()))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := client.Fetch(ctx, domain.Channel{ID: "UC0000000000000000000001"}, "", "")
	if err == nil {
		t.Fatal("cancelled request succeeded")
	}
}

func serveAtomFeed(t *testing.T, writer http.ResponseWriter, request *http.Request) {
	t.Helper()
	if got := request.URL.Path; got != "/feeds/videos.xml" {
		t.Errorf("path = %q", got)
	}
	if got := request.URL.Query().Get("channel_id"); got != "UC0000000000000000000001" {
		t.Errorf("channel_id = %q", got)
	}
	if request.Header.Get("If-None-Match") == `"feed-1"` &&
		request.Header.Get("If-Modified-Since") == "Thu, 10 Dec 2026 10:00:00 GMT" {
		writer.WriteHeader(http.StatusNotModified)
		return
	}
	writer.Header().Set("ETag", `"feed-1"`)
	writer.Header().Set("Last-Modified", "Thu, 10 Dec 2026 10:00:00 GMT")
	_, _ = writer.Write([]byte(atomFixture))
}

func requireFirstFeedItem(t *testing.T, item ports.ChannelFeedItem) {
	t.Helper()
	if item.ID != "video-one" || item.Title != "First & Public" ||
		!item.PublishedAt.Equal(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)) ||
		item.UpdatedAt.IsZero() {
		t.Fatalf("first item = %+v", item)
	}
}
