package domain

import (
	"strings"
	"testing"
)

func TestNormalizeAccessSite(t *testing.T) {
	for input, want := range map[string]string{
		"WWW.YouTube.COM": "youtube.com", "youtu.be": "youtube.com",
		"www.M.YouTube.com": "youtube.com", "music.youtube.com": "youtube.com",
		"WWW.Example.org": "example.org", "youtube.com.evil.test": "youtube.com.evil.test",
	} {
		got, err := NormalizeAccessSite(input)
		if err != nil || got != want {
			t.Errorf("NormalizeAccessSite(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"", "www.", "https://youtube.com", "youtube.com/path",
		"youtube.com:443", "user:secret@youtube.com", "youtube.com?secret", " youtube.com"} {
		if _, err := NormalizeAccessSite(input); err == nil {
			t.Errorf("NormalizeAccessSite(%q) accepted invalid scope", input)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("invalid scope error exposed input: %v", err)
		}
	}
}

func TestValidateProxyURL(t *testing.T) {
	for _, raw := range []string{
		"http://proxy.example",
		"https://user:secret@proxy.example:8443",
		"socks5://proxy.example:1080",
		"socks5h://user:secret@proxy.example:1080",
	} {
		if err := ValidateProxyURL(raw); err != nil {
			t.Errorf("ValidateProxyURL(%q): %v", raw, err)
		}
	}
	for _, raw := range []string{
		"",
		"http://[::1",
		"ftp://proxy.example",
		"http:///missing-host",
		"http://proxy.example:99999",
		"http://proxy.example/path",
		"http://proxy.example/?token=secret",
	} {
		if err := ValidateProxyURL(raw); err == nil {
			t.Errorf("ValidateProxyURL(%q) succeeded", raw)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("validation error exposed input: %v", err)
		}
	}
}

func TestMaskProxyURL(t *testing.T) {
	got := MaskProxyURL("socks5h://private-user:very-secret@proxy.example:1080")
	if strings.Contains(got, "private-user") || strings.Contains(got, "very-secret") ||
		got != "socks5h://redacted@proxy.example:1080" {
		t.Fatalf("masked URL = %q", got)
	}
	if got := MaskProxyURL("not a URL with secret"); got != "[invalid proxy]" {
		t.Fatalf("invalid URL mask = %q", got)
	}
}
