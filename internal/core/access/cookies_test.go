package access

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// marker is the secret that no error, log or message may contain.
const marker = "s3cr3t-c00kie-value"

func stamp(d time.Duration) string { return fmt.Sprint(when.Add(d).Unix()) }

// line writes one line of a cookies.txt.
func line(host, name, value, expires string) string {
	return strings.Join([]string{host, "TRUE", "/", "TRUE", expires, name, value}, "\t") + "\n"
}

// login is what a browser that is logged in to YouTube exports.
func login(value string) string {
	return "# Netscape HTTP Cookie File\n\n" +
		line(".youtube.com", "PREF", "tz=UTC", stamp(time.Hour)) +
		line(".youtube.com", "SAPISID", value+"-sapisid", stamp(400*24*time.Hour)) +
		line(".youtube.com", "__Secure-3PAPISID", value+"-3papisid", stamp(300*24*time.Hour)) +
		"#HttpOnly_" + line(".youtube.com", "LOGIN_INFO", value+"-login", stamp(200*24*time.Hour)) +
		line(".youtube.com", "YSC", value+"-ysc", "0")
}

func TestReadCookies(t *testing.T) {
	file := login(marker) +
		line(".google.com", "SID", "other-site-secret", stamp(time.Hour)) +
		line(".bank.example", "auth", "bank-secret", stamp(time.Hour)) +
		line(".youtube.com", "OLD", "gone", stamp(-time.Hour)) +
		"this line is no cookie\n"
	for name, data := range map[string]string{
		"unix": file, "windows": strings.ReplaceAll(file, "\n", "\r\n"), "with a mark": "\ufeff" + file,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ReadCookies([]byte(data), site, when)
			if err != nil {
				t.Fatal(err)
			}
			text := string(got.File)
			if !strings.HasPrefix(text, "# Netscape HTTP Cookie File\n") {
				t.Errorf("yt-dlp would not accept the header: %.40q", text)
			}
			for _, foreign := range []string{"google.com", "bank", "other-site-secret", "OLD", "no cookie"} {
				if strings.Contains(text, foreign) {
					t.Errorf("%q was kept", foreign)
				}
			}
			if strings.Count(text, marker) != 4 || !strings.Contains(text, "#HttpOnly_.youtube.com\t") {
				t.Errorf("cookies of the login are missing: %d", strings.Count(text, marker))
			}
			if want := when.Add(200 * 24 * time.Hour); !got.ExpiresAt.Equal(want) {
				t.Errorf("expires %s, want that of the login cookie, %s", got.ExpiresAt, want)
			}
			if got.Foreign != 2 {
				t.Errorf("foreign = %d, want 2", got.Foreign)
			}
		})
	}
}

func TestReadCookiesOfOtherSites(t *testing.T) {
	file := "# HTTP Cookie File\n" +
		line("example.com", "a", "1", stamp(time.Hour)) +
		line(".media.example.com", "b", "2", stamp(48*time.Hour)) +
		line(".notexample.com", "c", "3", stamp(99*time.Hour)) +
		line("example.com", "d", "4", "")
	got, err := ReadCookies([]byte(file), "example.com", when)
	if err != nil {
		t.Fatal(err)
	}
	if want := when.Add(48 * time.Hour); !got.ExpiresAt.Equal(want) || got.Foreign != 1 {
		t.Errorf("got %s and %d foreign, want the last expiry %s and 1", got.ExpiresAt, got.Foreign, want)
	}
	got, err = ReadCookies([]byte("# Netscape HTTP Cookie File\n"+line("example.com", "s", "1", "0")), "example.com", when)
	if err != nil || !got.ExpiresAt.IsZero() {
		t.Errorf("a login without an expiry: %s, %v", got.ExpiresAt, err)
	}
	// A cookie for the parent host is sent to the site, too.
	if _, err = ReadCookies([]byte(line(".example.com", "s", "1", "0")), "video.example.com", when); err != nil {
		t.Errorf("cookie of the parent host: %v", err)
	}
}

func TestReadCookiesRefuses(t *testing.T) {
	noLogin := "# Netscape HTTP Cookie File\n" + line(".youtube.com", "PREF", marker, stamp(time.Hour))
	expired := strings.ReplaceAll(login(marker), stamp(200*24*time.Hour), stamp(-time.Minute))
	for _, tt := range []struct {
		name, file, code string
		line             int
	}{
		{"empty", "", "empty", 0},
		{"only comments", "# Netscape HTTP Cookie File\n\n", "empty", 0},
		{"json", `[{"domain": ".youtube.com", "name": "SID", "value": "` + marker + `"}]`, "json", 0},
		{"a header copied from the browser", "SID=" + marker + "; HSID=" + marker, "not_cookies", 1},
		{"spaces instead of tabs", "# Netscape HTTP Cookie File\n" + strings.ReplaceAll(line(".youtube.com", "SID", marker, "0"), "\t", " "), "not_cookies", 2},
		{"binary", "\x00\x01\x02" + marker, "not_cookies", 1},
		{"another site", "# Netscape HTTP Cookie File\n" + line(".example.com", "a", marker, "0"), "other_site", 0},
		{"a site that only looks similar", line(".evilyoutube.com", "SAPISID", marker, "0"), "other_site", 0},
		{"not logged in", noLogin, "no_login", 0},
		{"login has ended", expired, "expired", 0},
		{"too large", strings.Repeat("#", maxCookieFile+1), "too_large", 0},
		{"too many", "# Netscape HTTP Cookie File\n" + strings.Repeat(line(".youtube.com", "a", "b", "0"), maxCookies+1), "too_large", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ReadCookies([]byte(tt.file), site, when)
			var refusal *CookieError
			if !errors.As(err, &refusal) {
				t.Fatalf("err = %v, want a *CookieError", err)
			}
			if refusal.Code != tt.code || refusal.Line != tt.line {
				t.Errorf("code %q line %d, want %q line %d", refusal.Code, refusal.Line, tt.code, tt.line)
			}
			if strings.Contains(err.Error(), marker) {
				t.Errorf("the error repeats the file: %v", err)
			}
		})
	}
}

func TestLooksLikeCookies(t *testing.T) {
	for file, want := range map[string]bool{
		login(marker):                                        true,
		line(".youtube.com", "a", "b", "0"):                  true,
		"\ufeff# Netscape HTTP Cookie File\r\n":              true,
		`[{"domain":".youtube.com","name":"a","value":"b"}]`: true,
		`{"url":"https://www.youtube.com","cookies":[{"domain":".youtube.com","name":"a","value":"b"}]}`: true,
		"text\n.youtube.com   TRUE / FALSE 1893456000.5 SID value\n":                                     true,
		"#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t0\tSID\tvalue":                                           true,
		"SID=abc; HSID=def; SSID=ghi":                                                                    true,
		"Cookie: a=b":                                                                                    true,
		"my auth-token=abc":                                                                              true,
		"https://example.com/watch?SID=abc&sessionid=1\n":                                                false,
		`{"cookies":[]}`:                                                                                 false,
		`{"title":"cookies are TRUE"}`:                                                                   false,
		"example.com is TRUE / FALSE 12":                                                                 false,
		"https://youtu.be/jNQXAC9IVRw\nhttps://youtu.be/dQw4w9WgXcQ\n":                                   false,
		"# my links\nhttps://youtu.be/jNQXAC9IVRw\ttitle\ta\tb\tc\td\te":                                 false,
		"": false,
	} {
		if got := LooksLikeCookies([]byte(file)); got != want {
			t.Errorf("%.40q: got %t, want %t", file, got, want)
		}
	}
}

func TestRenewCookies(t *testing.T) {
	base := login("old")
	set := func(file, name, value string) string {
		var out strings.Builder
		for text := range strings.Lines(file) {
			fields := strings.Split(text, "\t")
			if len(fields) == 7 && fields[5] == name {
				fields[6] = value + "\n"
			}
			out.WriteString(strings.Join(fields, "\t"))
		}
		return out.String()
	}
	drop := func(file, name string) string {
		var out strings.Builder
		for text := range strings.Lines(file) {
			if !strings.Contains(text, "\t"+name+"\t") {
				out.WriteString(text)
			}
		}
		return out.String()
	}
	// yt-dlp drops the HttpOnly mark when it writes the file.
	written := strings.ReplaceAll(base, "#HttpOnly_", "")
	for _, tt := range []struct {
		name                   string
		stored, lent, returned string
		changed                bool
		want, reject           []string
		loggedOut              bool
	}{
		{name: "nothing new", stored: base, lent: base, returned: written},
		{name: "a renewed cookie", stored: base, lent: base, returned: set(written, "YSC", "new-ysc"), changed: true, want: []string{"new-ysc"}},
		{name: "another call renewed a different one", stored: set(base, "PREF", "theirs"), lent: base,
			returned: set(written, "YSC", "new-ysc"), changed: true, want: []string{"theirs", "new-ysc"}},
		{name: "an old value does not undo a newer one", stored: set(base, "YSC", "newer"), lent: base, returned: written, want: []string{"newer"}},
		{name: "a new cookie", stored: base, lent: base, returned: written + line(".youtube.com", "NEW", "fresh", "0"), changed: true, want: []string{"fresh"}},
		{name: "cookies of other sites stay out", stored: base, lent: base, returned: written + line(".google.com", "NID", "tracker", "0"), reject: []string{"tracker"}},
		{name: "a cookie that is gone stays", stored: base, lent: base, returned: drop(written, "YSC"), want: []string{"old-ysc"}},
		{name: "logged out by the site", stored: base, lent: base, returned: drop(written, "LOGIN_INFO"), loggedOut: true},
		{name: "a file that was cut off", stored: base, lent: base, returned: written[:strings.Index(written, "3papisid")]},
		{name: "an empty file", stored: base, lent: base, returned: ""},
		{name: "damaged", stored: base, lent: base, returned: "garbage\n"},
		{name: "too large", stored: base, lent: base, returned: written + strings.Repeat("#", maxCookieFile)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := renewCookies(site, []byte(tt.stored), []byte(tt.lent), []byte(tt.returned), when)
			if got.changed != tt.changed || got.loggedOut != tt.loggedOut {
				t.Fatalf("changed %t, logged out %t; want %t, %t", got.changed, got.loggedOut, tt.changed, tt.loggedOut)
			}
			for _, want := range tt.want {
				if !strings.Contains(string(got.file), want) {
					t.Errorf("%q is missing", want)
				}
			}
			for _, reject := range tt.reject {
				if strings.Contains(string(got.file), reject) {
					t.Errorf("%q was stored", reject)
				}
			}
			if _, err := ReadCookies(got.file, site, when); err != nil {
				t.Errorf("the stored file is no longer usable: %v", err)
			}
		})
	}
}

func FuzzReadCookies(f *testing.F) {
	f.Add([]byte(login("x")), site)
	f.Add([]byte("a\tTRUE\t/\tFALSE\t1.5\tn\tv"), "a")
	f.Add([]byte("#HttpOnly_"), "example.com")
	f.Fuzz(func(t *testing.T, data []byte, host string) {
		got, err := ReadCookies(data, host, when)
		if err != nil {
			var refusal *CookieError
			if !errors.As(err, &refusal) {
				t.Fatalf("unexpected error type %T", err)
			}
			return
		}
		again, err := ReadCookies(got.File, host, when)
		if err != nil || string(again.File) != string(got.File) {
			t.Fatalf("reading the result again gives something else: %v", err)
		}
		renewCookies(host, got.File, got.File, data, when)
	})
}

var _ = domain.Session{}
