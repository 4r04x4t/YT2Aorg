package access

import (
	"strings"
	"testing"
)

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

func TestMaskProxyURLHidesCredentials(t *testing.T) {
	got := MaskProxyURL("socks5h://private-user:very-secret@proxy.example:1080")
	if strings.Contains(got, "private-user") || strings.Contains(got, "very-secret") ||
		got != "socks5h://redacted@proxy.example:1080" {
		t.Fatalf("masked URL = %q", got)
	}
	if got := MaskProxyURL("not a URL with secret"); got != "[invalid proxy]" {
		t.Fatalf("invalid URL mask = %q", got)
	}
}
