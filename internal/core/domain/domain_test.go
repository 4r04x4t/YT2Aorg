package domain

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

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
		{Info{Filesize: math.MaxInt64}, math.MaxInt64},
	}
	for _, tt := range tests {
		if got, err := tt.info.EstimatedSize(); err != nil || got != tt.want {
			t.Errorf("EstimatedSize(%+v) = %d, %v; want %d, nil", tt.info, got, err, tt.want)
		}
	}
}

func TestEstimatedSizeDoesNotWrap(t *testing.T) {
	tests := []Info{
		{RequestedFormats: []Format{{Filesize: math.MaxInt64}, {Filesize: math.MaxInt64}}},
		{Duration: 10, Tbr: math.MaxFloat64},
		{Duration: 10, RequestedFormats: []Format{{}, {Tbr: math.MaxFloat64}}},
		{RequestedFormats: []Format{{}, {Filesize: math.MaxInt64}, {Filesize: 1}}},
	}
	for _, info := range tests {
		if _, err := info.EstimatedSize(); !errors.Is(err, ErrInvalidInfo) {
			t.Errorf("EstimatedSize(%+v): err=%v, want ErrInvalidInfo", info, err)
		}
	}
}

func FuzzEstimatedSize(f *testing.F) {
	f.Add(int64(100), int64(50))
	f.Add(int64(math.MaxInt64), int64(1))
	f.Add(int64(0), int64(1))
	f.Fuzz(func(t *testing.T, a, b int64) {
		info := Info{RequestedFormats: []Format{{Filesize: a}, {Filesize: b}}}
		got, err := info.EstimatedSize()
		switch {
		case a <= 0 || b <= 0:
			if err != nil || got != 0 {
				t.Fatalf("unknown estimate = %d, err=%v", got, err)
			}
		case a > math.MaxInt64-b:
			if !errors.Is(err, ErrInvalidInfo) {
				t.Fatalf("overflow estimate = %d, err=%v", got, err)
			}
		case err != nil || got != a+b:
			t.Fatalf("estimate = %d, err=%v, want %d", got, err, a+b)
		}
	})
}

func TestJobOptionsDurableRemovesLocalFetchSecrets(t *testing.T) {
	original := JobOptions{
		Collection: "preservation",
		Fetch: FetchOptions{
			Proxy:       "socks5://user:secret@example.test:1080",
			CookiesFile: "/private/cookies.txt",
			Streams:     StreamsSeparate,
		},
	}
	durable := original.Durable()
	if durable.Fetch.Proxy != "" || durable.Fetch.CookiesFile != "" {
		t.Fatalf("durable fetch = %+v", durable.Fetch)
	}
	if durable.Collection != original.Collection || durable.Fetch.Streams != StreamsSeparate {
		t.Fatalf("non-secret options changed: %+v", durable)
	}
	if original.Fetch.Proxy == "" || original.Fetch.CookiesFile == "" {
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

func TestStreamNotStartedErrorNamesTheStartTime(t *testing.T) {
	start := time.Date(2026, 12, 24, 19, 0, 0, 0, time.FixedZone("CET", 3600))
	if got := (&StreamNotStartedError{StartsAt: start}).Error(); !strings.Contains(got, "2026-12-24T18:00:00Z") {
		t.Errorf("error = %q, want the start time in UTC", got)
	}
	if got := (&StreamNotStartedError{}).Error(); strings.Contains(got, "0001") {
		t.Errorf("error = %q invents a start time", got)
	}
}
