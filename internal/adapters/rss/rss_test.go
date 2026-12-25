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
    <yt:videoId>abcdefghijk</yt:videoId>
    <yt:channelId>UC0000000000000000000001</yt:channelId>
    <title>First &amp; Public</title>
    <link rel="alternate" href="https://www.youtube.com/watch?v=abcdefghijk"/>
    <published>2026-12-10T10:00:00+00:00</published>
    <updated>2026-12-10T10:30:00+00:00</updated>
  </entry>
  <entry>
    <yt:videoId>0123456789_</yt:videoId>
    <title>Second</title>
    <link rel="alternate" href="https://www.youtube.com/watch?v=0123456789_"/>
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
	if result.NotModified || len(result.Items) != 2 || result.ETag != `"feed-1"` || result.Title != "Invented channel" {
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

func TestClientReplacesValidatorsOnFreshFeed(t *testing.T) {
	tests := []struct {
		name              string
		status            int
		etag, modified    string
		wantETag, wantMod string
	}{
		{"fresh without validators", http.StatusOK, "", "", "", ""},
		{"fresh with new etag", http.StatusOK, `"new"`, "", `"new"`, ""},
		{"not modified without headers", http.StatusNotModified, "", "", `"old"`, "old-date"},
		{"not modified with new etag", http.StatusNotModified, `"new"`, "", `"new"`, "old-date"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("ETag", tt.etag)
				w.Header().Set("Last-Modified", tt.modified)
				w.WriteHeader(tt.status)
				if tt.status == http.StatusOK {
					_, _ = w.Write([]byte(atomFixture))
				}
			}))
			t.Cleanup(server.Close)
			client := New(server.URL, WithHTTPClient(server.Client()))
			result, err := client.Fetch(t.Context(), domain.Channel{ID: "UC0000000000000000000001"}, `"old"`, "old-date")
			if err != nil {
				t.Fatal(err)
			}
			if result.ETag != tt.wantETag || result.LastModified != tt.wantMod {
				t.Fatalf("validators = %q, %q; want %q, %q",
					result.ETag, result.LastModified, tt.wantETag, tt.wantMod)
			}
		})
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

func TestFeedBuildsCanonicalURLsFromValidatedVideoIDs(t *testing.T) {
	t.Parallel()

	feed := strings.Replace(atomFixture, "https://www.youtube.com/watch?v=abcdefghijk",
		"http://127.0.0.1/private", 1)
	items, err := parseFeed([]byte(feed))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := items[0].URL, "https://www.youtube.com/watch?v=abcdefghijk"; got != want {
		t.Fatalf("feed URL = %q, want %q", got, want)
	}
	for _, invalid := range []string{"../../etc", "abcde/ghijk", "abcdefghij!", "abcdefghij", "abcdefghijkl"} {
		t.Run(invalid, func(t *testing.T) {
			feed := strings.Replace(atomFixture, "<yt:videoId>abcdefghijk</yt:videoId>",
				"<yt:videoId>"+invalid+"</yt:videoId>", 1)
			if _, err := parseFeed([]byte(feed)); err == nil {
				t.Fatal("invalid feed video ID accepted")
			}
		})
	}
}

func TestFeedTellsShortsFromVideos(t *testing.T) {
	t.Parallel()

	for link, want := range map[string]string{
		"https://www.youtube.com/shorts/abcdefghijk":       "https://www.youtube.com/shorts/abcdefghijk",
		"https://www.youtube.com/shorts/../../private?x=1": "https://www.youtube.com/shorts/abcdefghijk",
		"https://www.youtube.com.example.test/shorts/abc":  "https://www.youtube.com/watch?v=abcdefghijk",
	} {
		items, err := parseFeed([]byte(strings.Replace(atomFixture, "https://www.youtube.com/watch?v=abcdefghijk", link, 1)))
		if err != nil || items[0].URL != want {
			t.Errorf("%s became %q, %v; want %q", link, items[0].URL, err, want)
		}
	}
}

// A rate limit must pause the whole site, which only a bot check does. Other
// errors, such as the 404 of a removed channel, must not.
func TestClientReportsARateLimitAsBotCheck(t *testing.T) {
	t.Parallel()

	for code, want := range map[int]bool{
		http.StatusTooManyRequests: true, http.StatusForbidden: false,
		http.StatusNotFound: false, http.StatusInternalServerError: false,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
		client := New(server.URL, WithHTTPClient(server.Client()))
		_, err := client.Fetch(t.Context(), domain.Channel{ID: "UC0000000000000000000001"}, "", "")
		server.Close()
		if err == nil || errors.Is(err, domain.ErrBotCheck) != want {
			t.Errorf("status %d = %v", code, err)
		}
	}
}

func TestClientRejectsMalformedChannelIDs(t *testing.T) {
	t.Parallel()

	client := New("https://example.test")
	for _, id := range []string{"UC000000000000000000000/", "UC000000000000000000000?", "UC000000000000000000000!"} {
		t.Run(id, func(t *testing.T) {
			if _, err := client.endpoint(id); err == nil {
				t.Fatal("invalid channel ID accepted")
			}
		})
	}
}

func TestClientRestrictsRedirectsToOriginalOrigin(t *testing.T) {
	t.Parallel()

	var targetRequests atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetRequests.Add(1)
		_, _ = w.Write([]byte(atomFixture))
	}))
	t.Cleanup(target.Close)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/private?token=synthetic-secret", http.StatusFound)
	}))
	t.Cleanup(source.Close)
	client := New(source.URL, WithHTTPClient(source.Client()))
	_, err := client.Fetch(t.Context(), domain.Channel{ID: "UC0000000000000000000001"}, "", "")
	if err == nil {
		t.Fatal("cross-origin redirect was accepted")
	}
	if strings.Contains(err.Error(), "synthetic-secret") {
		t.Fatal("redirect error exposed the target query")
	}
	if got := targetRequests.Load(); got != 0 {
		t.Fatalf("redirect target received %d requests", got)
	}
}

func TestClientHonorsCustomRedirectPolicy(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/feed", http.StatusFound)
	}))
	t.Cleanup(server.Close)
	refused := errors.New("custom redirect refusal")
	httpClient := server.Client()
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return refused }
	client := New(server.URL, WithHTTPClient(httpClient))
	_, err := client.Fetch(t.Context(), domain.Channel{ID: "UC0000000000000000000001"}, "", "")
	if !errors.Is(err, refused) {
		t.Fatalf("redirect error = %v, want custom refusal", err)
	}
}

func TestClientBoundsSameOriginRedirects(t *testing.T) {
	t.Parallel()

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	t.Cleanup(server.Close)
	httpClient := server.Client()
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return nil }
	client := New(server.URL, WithHTTPClient(httpClient))
	_, err := client.Fetch(t.Context(), domain.Channel{ID: "UC0000000000000000000001"}, "", "")
	if err == nil || requests.Load() != 10 {
		t.Fatalf("redirect loop: requests=%d error=%v", requests.Load(), err)
	}
}

func TestClientAllowsSameOriginRedirect(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feeds/videos.xml" {
			http.Redirect(w, r, "/feed", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(atomFixture))
	}))
	t.Cleanup(server.Close)
	client := New(server.URL, WithHTTPClient(server.Client()))
	result, err := client.Fetch(t.Context(), domain.Channel{ID: "UC0000000000000000000001"}, "", "")
	if err != nil || len(result.Items) != 2 {
		t.Fatalf("same-origin redirect: %d items, %v", len(result.Items), err)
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
	if item.ID != "abcdefghijk" || item.Title != "First & Public" ||
		!item.PublishedAt.Equal(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)) ||
		item.UpdatedAt.IsZero() {
		t.Fatalf("first item = %+v", item)
	}
}
