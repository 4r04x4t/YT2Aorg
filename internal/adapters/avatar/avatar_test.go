package avatar

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetcherBoundsImagesAndRedirectHost(t *testing.T) {
	t.Parallel()

	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = io.WriteString(w, "other")
	}))
	t.Cleanup(other.Close)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/ok":
			w.Header().Set("Content-Type", "image/png")
			_, _ = io.WriteString(w, "image")
		case "/large":
			w.Header().Set("Content-Type", "image/png")
			_, _ = io.WriteString(w, strings.Repeat("x", 8))
		case "/other":
			http.Redirect(w, request, other.URL, http.StatusFound)
		default:
			http.Error(w, "no", http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	fetcher := New(5)
	if New(0).maxBytes != defaultMaxBytes {
		t.Fatal("default avatar limit not applied")
	}
	data, contentType, err := fetcher.Fetch(t.Context(), server.URL+"/ok")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "image" || contentType != "image/png" {
		t.Fatalf("avatar = %q %q", data, contentType)
	}
	if _, _, err := fetcher.Fetch(t.Context(), server.URL+"/large"); err == nil {
		t.Fatal("large avatar accepted")
	}
	if _, _, err := fetcher.Fetch(t.Context(), server.URL+"/other"); err == nil {
		t.Fatal("cross-host redirect accepted")
	}
	if _, _, err := fetcher.Fetch(t.Context(), "file:///tmp/avatar"); err == nil {
		t.Fatal("non-HTTP avatar accepted")
	}
	if _, _, err := fetcher.Fetch(t.Context(), "http://[invalid"); err == nil {
		t.Fatal("malformed avatar URL accepted")
	}
	if _, _, err := fetcher.Fetch(t.Context(), server.URL+"/missing"); err == nil {
		t.Fatal("HTTP error accepted")
	}
}

func TestFetcherRejectsNonImagesAndCancellation(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/wait" {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html>")
	}))
	t.Cleanup(server.Close)
	fetcher := New(100)
	if _, _, err := fetcher.Fetch(t.Context(), server.URL); err == nil {
		t.Fatal("non-image accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := fetcher.Fetch(ctx, server.URL+"/wait"); err == nil {
		t.Fatal("cancelled fetch succeeded")
	}
}
