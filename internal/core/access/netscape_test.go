package access

import (
	"strings"
	"testing"
	"time"
)

func TestParseNetscapeCookiesKeepsValidCookiesAndTracksExpiry(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	input := strings.Join([]string{
		"# Netscape HTTP Cookie File",
		".example.test\tTRUE\t/\tTRUE\t1735776000\tsid\tprivate",
		"#HttpOnly_.example.test\tTRUE\t/\tFALSE\t0\tcsrf\tvalue",
		".example.test\tTRUE\t/\tFALSE\t1735603200\told\tstale",
		"",
	}, "\n")

	got, err := ParseNetscapeCookies([]byte(input), now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got.Cookies), "sid\tprivate") ||
		!strings.Contains(string(got.Cookies), "#HttpOnly_.example.test") ||
		strings.Contains(string(got.Cookies), "\told\t") {
		t.Fatalf("unexpected normalized cookie file: %q", got.Cookies)
	}
	wantExpiry := time.Unix(1735776000, 0).UTC()
	if !got.ExpiresAt.Equal(wantExpiry) {
		t.Fatalf("expiry = %v, want %v", got.ExpiresAt, wantExpiry)
	}
}

func TestParseNetscapeCookiesRejectsMalformedRowsWithoutEchoingSecrets(t *testing.T) {
	for _, row := range []string{
		"example.test\tTRUE\t/\tTRUE\t0\tsecret",
		"example.test\tMAYBE\t/\tTRUE\t0\tname\tvery-secret",
		"example.test\tTRUE\t/\tTRUE\tnot-a-time\tname\tvery-secret",
	} {
		_, err := ParseNetscapeCookies([]byte(row), time.Now())
		if err == nil {
			t.Fatalf("ParseNetscapeCookies(%q) succeeded, want error", row)
		}
		if strings.Contains(err.Error(), "very-secret") || strings.Contains(err.Error(), "secret") {
			t.Fatalf("error contains cookie data: %v", err)
		}
	}
}

func TestParseNetscapeCookiesRequiresAtLeastOneUnexpiredCookie(t *testing.T) {
	now := time.Unix(100, 0)
	_, err := ParseNetscapeCookies([]byte("example.test\tTRUE\t/\tTRUE\t99\tname\tvalue"), now)
	if err == nil {
		t.Fatal("expired-only cookie file was accepted")
	}
	_, err = ParseNetscapeCookies([]byte("# Netscape HTTP Cookie File\n"), now)
	if err == nil {
		t.Fatal("empty cookie file was accepted")
	}
}
