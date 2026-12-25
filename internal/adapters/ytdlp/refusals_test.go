package ytdlp

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// TestClassifyRefusals reads the texts with which yt-dlp's extractors refuse a
// video, collected from the source of yt-dlp 2026.12.12; X stands for a part that
// is filled in at run time. Each was sorted by hand. "login" is the only group
// that may be archived after a login although the site says nothing about it, so
// a new text belongs there only when a free account is really enough.
func TestClassifyRefusals(t *testing.T) {
	kinds := map[string]error{
		"login": domain.ErrLoginRequired, "age": domain.ErrAgeRestricted, "members": domain.ErrMembersOnly,
		"accounts": domain.ErrAccountsOnly, "private": domain.ErrPrivateContent, "bot": domain.ErrBotCheck, "rate": domain.ErrRateLimited,
		"unavailable": domain.ErrUnavailable, "none": nil,
	}
	file, err := os.Open(filepath.Join("testdata", "refusals.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	seen := map[string]int{}
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		var row struct {
			Want, Site, Text string
			LoginHint        bool `json:"login_hint"`
		}
		if err := json.Unmarshal(lines.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		want, known := kinds[row.Want]
		if !known {
			t.Fatalf("unknown kind %q", row.Want)
		}
		seen[row.Want]++
		text := "ERROR: [" + row.Site + "] x: " + row.Text
		if row.LoginHint {
			text += "." + loginHint
		}
		if got := Classify(text); !errors.Is(got, want) || got != nil && want == nil ||
			want != nil && got != want {
			t.Errorf("%s: %s\n got %v\nwant %v", row.Site, row.Text, got, want)
		}
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	for kind := range kinds {
		if seen[kind] == 0 {
			t.Errorf("no text of the kind %q", kind)
		}
	}
}

func TestClassifyRefusalsAmongOtherErrors(t *testing.T) {
	for _, tt := range []struct {
		name, text string
		want       error
	}{
		{"password hint instead of cookies", "ERROR: [goplay] x: Log in to go on. Use --username and --password, --netrc-cmd, or --netrc (goplay) to provide account credentials", domain.ErrAccountsOnly},
		{"advice inside a sentence", "ERROR: [facebook] x: No video found. Check if this post is accessible in your browser without being logged-in. If it is not, then use --cookies-from-browser or --cookies for the authentication. Otherwise, please report it", nil},
		{"the request has a telling name", "ERROR: [nebula] x: Unable to download subscription info: HTTP Error 500: Internal Server Error", nil},
		{"the request has a telling name and a cause", "ERROR: [x] y: Unable to download members page (caused by timeout)", nil},
		{"age and membership", "ERROR: [x] y: This age-restricted video is for premium members", domain.ErrMembersOnly},
		{"registered users of a site with free accounts, but only some", "ERROR: [vtm] y: This video is only available for registered users who follow this account." + loginHint, domain.ErrPrivateContent},
		{"the site of a page name does not count", "ERROR: [generic] vtm: This video is only available for registered users." + loginHint, domain.ErrAccountsOnly},
		{"signing in is not the whole text", "ERROR: [youtube] x: Please sign in to see what others watch." + loginHint, domain.ErrAccountsOnly},
	} {
		if got := Classify(tt.text); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

// Too many requests are no bot check, although the site is left alone in the same way.
func TestARateLimitIsNoBotCheck(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]error{
		"ERROR: [youtube] a: Unable to download webpage: HTTP Error 429: Too Many Requests":         domain.ErrRateLimited,
		"ERROR: unable to download video data: HTTP Error 403: Forbidden":                           domain.ErrRateLimited,
		"ERROR: [youtube] a: Sign in to confirm you're not a bot. HTTP Error 429":                   domain.ErrBotCheck,
		"ERROR: [youtube] a: Video unavailable. YouTube is requiring a captcha challenge before it": domain.ErrBotCheck,
	} {
		if got := Classify(text); got != want || !errors.Is(got, domain.ErrBotCheck) {
			t.Errorf("%q is %v, want %v", text, got, want)
		}
	}
}
