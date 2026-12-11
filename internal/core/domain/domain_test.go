package domain

import (
	"errors"
	"testing"
)

func TestAccessFailurePreservesCauseWithoutExposingRecordIDs(t *testing.T) {
	err := &AccessFailure{Cause: ErrBotCheck, SessionID: "private-session-id", ProxyID: "private-proxy-id"}
	if !errors.Is(err, ErrBotCheck) || err.Error() != ErrBotCheck.Error() {
		t.Fatalf("access failure = %v", err)
	}
}

func TestParseInfo(t *testing.T) {
	tests := []struct {
		name    string
		json    string
		wantErr bool
	}{
		{name: "minimal valid", json: `{"id":"a","extractor":"youtube","webpage_url":"https://www.youtube.com/watch?v=a"}`},
		{name: "missing id", json: `{"extractor":"youtube","webpage_url":"u"}`, wantErr: true},
		{name: "missing extractor", json: `{"id":"a","webpage_url":"u"}`, wantErr: true},
		{name: "missing webpage_url", json: `{"id":"a","extractor":"youtube"}`, wantErr: true},
		{name: "not json", json: `{`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := ParseInfo([]byte(tt.json))
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidInfo) {
					t.Fatalf("err = %v, want ErrInvalidInfo", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if string(info.Raw) != tt.json {
				t.Errorf("Raw = %q, want original document", info.Raw)
			}
		})
	}
}

func TestParseInfoNullDescription(t *testing.T) {
	info, err := ParseInfo([]byte(`{"id":"a","extractor":"x","webpage_url":"u","description":null}`))
	if err != nil {
		t.Fatal(err)
	}
	if info.Description != nil {
		t.Errorf("Description = %v, want nil", *info.Description)
	}
}

func TestEstimatedSize(t *testing.T) {
	tests := []struct {
		info Info
		want int64
	}{
		{Info{Filesize: 10, FilesizeApprox: 20}, 10},
		{Info{FilesizeApprox: 20}, 20},
		{Info{}, 0},
		{Info{Tbr: 800, Duration: 10}, 1_000_000},
		{Info{Filesize: 5, RequestedFormats: []Format{{Filesize: 100}, {FilesizeApprox: 50}}}, 150},
		{Info{Duration: 10, RequestedFormats: []Format{{Filesize: 100}, {Tbr: 128}}}, 100 + 160_000},
		{Info{FilesizeApprox: 999, RequestedFormats: []Format{{Filesize: 100}, {}}}, 0},
	}
	for _, tt := range tests {
		if got := tt.info.EstimatedSize(); got != tt.want {
			t.Errorf("EstimatedSize(%+v) = %d, want %d", tt.info, got, tt.want)
		}
	}
}

func TestJobOptionsDurableRemovesLocalFetchSecrets(t *testing.T) {
	original := JobOptions{
		Collection: "preservation",
		Fetch: FetchOptions{
			Proxy:           "socks5://user:secret@example.test:1080",
			CookiesFile:     "/private/cookies.txt",
			CookieData:      []byte("secret"),
			CookiesExplicit: true,
			ProxyExplicit:   true,
			Streams:         StreamsSeparate,
		},
	}
	durable := original.Durable()
	if durable.Fetch.Proxy != "" || durable.Fetch.CookiesFile != "" || durable.Fetch.CookieData != nil ||
		durable.Fetch.CookiesExplicit || durable.Fetch.ProxyExplicit {
		t.Fatalf("durable fetch = %+v", durable.Fetch)
	}
	if durable.Collection != original.Collection || durable.Fetch.Streams != StreamsSeparate {
		t.Fatalf("non-secret options changed: %+v", durable)
	}
	if original.Fetch.Proxy == "" || original.Fetch.CookiesFile == "" || len(original.Fetch.CookieData) == 0 {
		t.Fatal("durable conversion mutated the original")
	}
}

func TestMetadataSetGet(t *testing.T) {
	m := Metadata{}
	m.Set("title", "A")
	m.Set("collection", "one", "", "two")
	m.Set("empty", "")
	if got := m.Get("title"); got != "A" {
		t.Errorf("Get(title) = %q", got)
	}
	if got := m["collection"]; len(got) != 2 || got[1] != "two" {
		t.Errorf("collection = %v", got)
	}
	if _, ok := m["empty"]; ok {
		t.Error("empty key should be removed")
	}
	if got := m.Get("missing"); got != "" {
		t.Errorf("Get(missing) = %q", got)
	}
	m.Set("title")
	if _, ok := m["title"]; ok {
		t.Error("Set with no values should delete the key")
	}
}

func TestFetchOptionsMode(t *testing.T) {
	if got := (FetchOptions{}).Mode(); got != StreamsMux {
		t.Errorf("default mode = %q", got)
	}
	if got := (FetchOptions{Streams: StreamsSeparate}).Mode(); got != StreamsSeparate {
		t.Errorf("mode = %q", got)
	}
}

func TestStreams(t *testing.T) {
	if (Info{}).Streams() != 1 || (Info{RequestedFormats: make([]Format, 2)}).Streams() != 2 {
		t.Error("Streams")
	}
}
