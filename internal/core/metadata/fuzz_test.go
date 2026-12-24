package metadata

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// FuzzScrub checks that Scrub never panics, returns valid JSON or one of its two
// documented errors, and leaves no request part, unknown request header or
// media address with a query in any document.
func FuzzScrub(f *testing.F) {
	for _, site := range privacySites {
		raw, err := privacyFixtures.ReadFile("testdata/privacy/" + site.site + ".json")
		if err != nil {
			f.Fatal(err)
		}
		f.Add(raw)
	}
	for _, seed := range []string{
		``, `[]`, `{"a":1} x`, `{"cookies":1,"http_headers":[],"fragments":{"path":7},"_type":"url","url":"//a@b/?sig=1;c"}`,
		`{"id":"a&ip=1.2","webpage_url":"https://h/ks/?x=/a&ip=1.2.3","webpage_url_basename":"ks"}`,
		`{"webpage_url":"https://h/ip/ip/1.2.3.4/%2F%3Fip%3D1.2.3.4&x=%2222.33.44.55","__files_to_move":{"/a/b":"~/c"}}`,
		"{\"title\":\"\u2028\\\\u2028\\u2029 %222001:db8::7:0x\"}",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		out, err := Scrub(raw)
		if err != nil {
			if !errors.Is(err, domain.ErrInvalidInfo) && !errors.Is(err, domain.ErrUnsupportedURL) {
				t.Fatalf("err = %v, want ErrInvalidInfo or ErrUnsupportedURL", err)
			}
			return
		}
		var doc any
		dec := json.NewDecoder(bytes.NewReader(out))
		dec.UseNumber()
		if err := dec.Decode(&doc); err != nil {
			t.Fatalf("invalid JSON: %v in %q", err, out)
		}
		assertNoRequestParts(t, "", doc)
	})
}

// assertNoRequestParts checks v, the value of key or an element of its list.
func assertNoRequestParts(t *testing.T, key string, v any) {
	t.Helper()
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			assertNoRequestParts(t, key, x)
		}
	case map[string]any:
		for k, x := range v {
			if requestKeys[k] {
				t.Errorf("%s kept", k)
			}
			if link, ok := x.(string); ok && k == "manifest_url" && strings.Contains(link, "?") {
				t.Errorf("%s = %q kept", k, link)
			}
			if key == "http_headers" && strings.EqualFold(k, "authorization") {
				t.Errorf("header %s kept", k)
			}
			assertNoRequestParts(t, k, x)
		}
	}
}

// FuzzLinks puts a secret into a link at a place the fuzzer chooses and checks
// that neither a page link nor a media address publishes it.
func FuzzLinks(f *testing.F) {
	for _, seed := range [][2]string{
		{"", ""}, {"a=1&", "&b=2"}, {"x?y#", ";z"}, {"%3Fa%3D1%26", "%26b"}, {"~", "~"}, {"%", "%25"}, {"/ip/", "/1.2.3.4"},
	} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, before, after string) {
		link := "https://site.example/v?" + before + "&access_token=TESTSECRET&ip=203.0.113.9&" + after
		got := publicLink(link)
		if strings.Contains(got, "TESTSECRET") || strings.Contains(got, "203.0.113.9") {
			t.Errorf("publicLink(%q) = %q", link, got)
		}
		if again := cleanLink(cleanLink(link)); again != cleanLink(link) {
			t.Errorf("cleanLink(%q) is not stable: %q, then %q", link, cleanLink(link), again)
		}
		if !strings.HasPrefix(got, "https://site.example/v") {
			t.Errorf("publicLink(%q) = %q lost the page", link, got)
		}
		if !isTemporaryMedia(link) {
			t.Errorf("isTemporaryMedia(%q) = false", link)
		}
	})
}
