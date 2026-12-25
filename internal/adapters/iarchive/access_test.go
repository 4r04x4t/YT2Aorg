package iarchive

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestCheckKeys(t *testing.T) {
	answer := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }
	}
	refuse := func(code int, s3code string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { s3Error(code, s3code, "key "+testAccess)(w) }
	}
	for _, tt := range []struct {
		name     string
		handler  http.HandlerFunc
		ok       bool
		rejected bool
		says     string
	}{
		{name: "authorized", handler: answer(`{"authorized":true,"username":"me@example.org"}`), ok: true},
		{name: "user name only", handler: answer(`{"username":"me@example.org"}`), ok: true},
		{name: "error about the key", handler: answer(`{"error":"no such key ` + testAccess + `"}`), rejected: true, says: "no such key"},
		{name: "error about the signature", handler: answer(`{"error":"SignatureDoesNotMatch"}`), rejected: true, says: "SignatureDoesNotMatch"},
		{name: "outage", handler: answer(`{"error":"internal error, please try again later"}`), says: "try again later"},
		{name: "not authorized", handler: answer(`{"authorized":false}`), rejected: true},
		{name: "S3 rejects the key", handler: refuse(403, "InvalidAccessKeyId"), rejected: true},
		{name: "S3 rejects the secret", handler: refuse(403, "SignatureDoesNotMatch"), rejected: true},
		{name: "other refusal", handler: refuse(403, "AccessDenied")},
		{name: "overloaded", handler: refuse(503, "SlowDown")},
		{name: "page instead of an answer", handler: answer("<html>")},
		{name: "empty answer", handler: answer("{}")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var requests []*http.Request
			c, rec := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests = append(requests, r)
				tt.handler(w, r)
			}))
			err := c.CheckKeys(t.Context())
			if (err == nil) != tt.ok || errors.Is(err, domain.ErrArchiveKeys) != tt.rejected {
				t.Fatalf("err = %v, want ok=%t rejected=%t", err, tt.ok, tt.rejected)
			}
			if err != nil {
				assertNoSecret(t, err.Error())
				if !strings.Contains(err.Error(), tt.says) {
					t.Errorf("err = %v, want the server's words %q", err, tt.says)
				}
			}
			if len(requests) != 1 || len(rec.all()) != 0 {
				t.Fatalf("made %d requests and slept %v; want one try", len(requests), rec.all())
			}
			r := requests[0]
			if r.Method != http.MethodGet || r.URL.String() != "/?check_auth=1" ||
				r.Header.Get("Authorization") != "LOW "+testAccess+":"+testSecret {
				t.Errorf("request = %s %s", r.Method, r.URL)
			}
		})
	}
}

func TestCheckKeysWithoutKeys(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("asked the archive without keys")
	}))
	c.UseCredentials(Credentials{})
	err := c.CheckKeys(t.Context())
	if !errors.Is(err, ErrNoCredentials) || !errors.Is(err, domain.ErrArchiveKeys) {
		t.Errorf("err = %v", err)
	}
}

// TestCheckKeysNeverForwardsKeys checks that the keys stay with the server
// they were meant for, although GET requests may follow redirects.
func TestCheckKeysNeverForwardsKeys(t *testing.T) {
	other := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("redirect followed to %s with Authorization %t", r.URL, r.Header.Get("Authorization") != "")
	}))
	t.Cleanup(other.Close)
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/", http.StatusFound)
	}))
	if err := c.CheckKeys(t.Context()); err == nil || errors.Is(err, domain.ErrArchiveKeys) {
		t.Errorf("err = %v, want an unanswered question", err)
	}
}

// TestUploadTellsWhenNothingWasStored covers what a failed upload proves. Any
// doubt must leave the error unmarked, because the item may exist then.
func TestUploadTellsWhenNothingWasStored(t *testing.T) {
	const media, info = "a.webm", "a.info.json"
	busy, broken := slowDown, status(http.StatusInternalServerError)
	lost := func(http.ResponseWriter) { panic(http.ErrAbortHandler) }
	redirect := func(w http.ResponseWriter) {
		w.Header().Set("Location", "https://elsewhere.example/")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}
	for _, tt := range []struct {
		name    string
		file    string
		answers []func(http.ResponseWriter) // the last one repeats
		nothing bool
	}{
		{"busy until the end", media, []func(http.ResponseWriter){busy}, true},
		{"rejected keys", media, []func(http.ResponseWriter){s3Error(403, "InvalidAccessKeyId", "")}, true},
		{"access denied", media, []func(http.ResponseWriter){s3Error(403, "AccessDenied", "")}, true},
		{"redirect", media, []func(http.ResponseWriter){redirect}, true},
		{"one lost answer", media, []func(http.ResponseWriter){lost, busy}, false},
		{"one internal error", media, []func(http.ResponseWriter){busy, broken, busy}, false},
		{"lost answer, then denied", media, []func(http.ResponseWriter){lost, s3Error(403, "AccessDenied", "")}, false},
		{"second file refused", info, []func(http.ResponseWriter){busy}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			item := testItem(t, map[string]string{media: "video", info: "{}"}, media, info)
			fake := newFakeIA(t)
			fake.putHook = func(w http.ResponseWriter, r *http.Request, attempt int) bool {
				if !strings.HasSuffix(r.URL.Path, tt.file) {
					return false
				}
				tt.answers[min(attempt, len(tt.answers))-1](w)
				return true
			}
			c, _ := newTestClient(t, fake)
			err := c.Upload(t.Context(), item)
			if err == nil || errors.Is(err, domain.ErrNothingUploaded) != tt.nothing {
				t.Errorf("err = %v, want ErrNothingUploaded: %t", err, tt.nothing)
			}
		})
	}
}
