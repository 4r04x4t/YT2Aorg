package metadata

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// The fixtures in testdata/privacy are synthetic info.json documents of the
// sites of plan decision D8, with the URL shapes of their media servers. They
// describe one downloader with the address 203.0.113.9 or 2001:db8:85a3::7 and
// the account 987654321; every credential, signature and token in them holds
// the word TESTSECRET or the hash 0123456789abcdef0123456789abcdef.
//
//go:embed testdata/privacy/*.json
var privacyFixtures embed.FS

// privateMarkers are what must not survive, in lower case.
var privateMarkers = []string{
	"203.0.113.9", "3405803785", "cb007109", "cb00:7109", "2001:db8", // the address in every notation
	"987654321", "eyj1c2vyijo5odc2ntqzmjf9", // the account, also in base64
	"testsecret", "0123456789abcdef0123456789abcdef", // signatures, tokens and hashes
	"authorization", "cookie", "sessdata", "dedeuserid",
	"alice", // the local user
}

// anyEscapeRE is one percent-encoded byte.
var anyEscapeRE = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)

// leaks returns the private markers in doc, also inside percent-encoded text.
func leaks(doc string) []string {
	var found []string
	for depth := range 6 {
		lower := strings.ToLower(doc)
		for _, marker := range privateMarkers {
			if strings.Contains(lower, marker) {
				found = append(found, fmt.Sprintf("%q (decoded %d times)", marker, depth))
			}
		}
		doc = anyEscapeRE.ReplaceAllStringFunc(doc, func(esc string) string {
			b, err := url.PathUnescape(esc)
			if err != nil {
				return esc
			}
			return b
		})
	}
	return found
}

func readPrivacyFixture(t *testing.T, site string) []byte {
	t.Helper()
	raw, err := privacyFixtures.ReadFile("testdata/privacy/" + site + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// privacySites lists the fixtures with values that must be in the scrubbed
// document exactly as they are here.
var privacySites = []struct {
	site        string
	originalURL string            // the metadata field
	audio       bool              // an audio site
	kept        map[string]string // path in the document → JSON value
}{
	{
		site:        "youtube",
		originalURL: "https://www.youtube.com/watch?v=aBcDeFgHiJk",
		kept: map[string]string{
			"webpage_url":                    `"https://www.youtube.com/watch?v=aBcDeFgHiJk"`,
			"original_url":                   `"https://youtu.be/aBcDeFgHiJk?t=5"`,
			"channel_url":                    `"https://www.youtube.com/channel/UC0123456789abcdefghijkl"`,
			"thumbnail":                      `"https://i.ytimg.com/vi/aBcDeFgHiJk/hqdefault.jpg?sqp=-oaymwEmCOADEOgC8quKqQMa&rs=AOn4CLA9eLBatYv9WbkD4BbZ2Im"`,
			"description":                    "\"Line one\u2028line two\\nMy page: https://shop.example/?ref=video&code=SPRING\"",
			"formats.2.fragments.0.path":     `"sq/0/lmt/1700000000000001"`,
			"formats.2.vcodec":               `"vp09.00.40.08"`,
			"requested_downloads.0.filepath": `"aBcDeFgHiJk.webm"`,
		},
	},
	{
		site:        "twitch",
		originalURL: "https://www.twitch.tv/videos/2012345678",
		kept: map[string]string{
			"original_url":                `"https://www.twitch.tv/videos/2012345678?t=5m10s"`,
			"formats.0.fragments.0.url":   `"https://d1m7jfoe9zdc1j.cloudfront.net/abc_streamer_40000000001_1700000000/storyboards/2012345678-high-0.jpg"`,
			"formats.1.url":               `"https://d1m7jfoe9zdc1j.cloudfront.net/abc_streamer_40000000001_1700000000/chunked/index-dvr.m3u8"`,
			"formats.1.manifest_url":      `""`,
			"subtitles.rechat.0.url":      `"https://gql.twitch.tv/gql"`,
			"http_headers.Sec-Fetch-Mode": `"navigate"`,
		},
	},
	{
		site:        "vimeo",
		originalURL: "https://vimeo.com/76979871",
		kept: map[string]string{
			"original_url":               `"https://vimeo.com/76979871?share=copy"`,
			"thumbnail":                  `"https://i.vimeocdn.com/video/452001751-8216e0571c251a09d7a8387550942d89-d_1280?region=us"`,
			"formats.0.url":              `""`,
			"formats.1.fragments.0.path": `"0123/chop/segment-1.m4s"`,
			"formats.1.fragments.1.path": `""`,
			"formats.2.url":              `""`,
		},
	},
	{
		site:        "niconico",
		originalURL: "https://www.nicovideo.jp/watch/sm9",
		kept: map[string]string{
			"original_url":              `"https://www.nicovideo.jp/watch/sm9?ref=mypage"`,
			"thumbnail":                 `"https://img.cdn.nimg.jp/s/nicovideo/thumbnails/9/9.original/r1280x720l"`,
			"thumbnails.0.url":          `"https://nicovideo.cdn.nimg.jp/thumbnails/9/9"`,
			"subtitles.comments.0.data": `"[{\"fork\": \"main\", \"no\": 1}]"`,
		},
	},
	{
		site:        "bilibili",
		originalURL: "https://www.bilibili.com/video/BV1bK411W797?p=2",
		kept: map[string]string{
			"original_url":            `"https://www.bilibili.com/video/BV1bK411W797?p=2&spm_id_from=333.1007.top_right_bar"`,
			"subtitles.danmaku.0.url": `"https://comment.bilibili.com/62131.xml"`,
			"subtitles.ai-zh.0.url":   `""`,
			"formats.1.url":           `""`,
			"formats.1.manifest_url":  `""`,
		},
	},
	{
		site:        "soundcloud",
		originalURL: "https://soundcloud.com/ethmusic/lostin-powers-she-so-heavy",
		audio:       true,
		kept: map[string]string{
			"original_url": `"https://soundcloud.com/ethmusic/lostin-powers-she-so-heavy?utm_source=clipboard"`,
			"uploader_url": `"https://soundcloud.com/ethmusic"`,
			"url":          `""`,
		},
	},
}

// TestSitesLeakNothing checks the uploaded document and the item metadata of
// every D8 site, and that all values without a private part are unchanged down
// to the byte.
func TestSitesLeakNothing(t *testing.T) {
	for _, tt := range privacySites {
		t.Run(tt.site, func(t *testing.T) {
			raw := readPrivacyFixture(t, tt.site)
			if before := leaks(string(raw)); len(before) < 3 {
				t.Fatalf("the fixture holds too few private values to prove anything: %v", before)
			}
			out, err := Scrub(raw)
			if err != nil {
				t.Fatal(err)
			}
			if found := leaks(string(out)); len(found) > 0 {
				t.Errorf("the scrubbed document still contains %v", found)
			}
			assertNoIP(t, out)
			if _, err := domain.ParseInfo(out); err != nil {
				t.Errorf("ParseInfo(scrubbed) = %v", err)
			}

			before, after := jsonLeaves(t, raw), jsonLeaves(t, out)
			for path, want := range tt.kept {
				if after[path] != want {
					t.Errorf("%s = %s, want %s", path, after[path], want)
				}
			}
			assertUntouched(t, before, after)
			assertPublicMetadata(t, raw, tt.originalURL, tt.audio)
		})
	}
}

// assertUntouched fails when a value without a private part differs between
// the leaves of a document before and after scrubbing.
func assertUntouched(t *testing.T, before, after map[string]string) {
	t.Helper()
	untouched := 0
	for path, value := range before {
		key := path[strings.LastIndexByte(path, '.')+1:]
		switch {
		case len(leaks(value)) > 0 || key == "Referer":
			continue
		case mediaKeys[key] && strings.Contains(value, "?") && !strings.HasPrefix(path, "thumbnails."):
			if after[path] != `""` {
				t.Errorf("%s: media address with a query kept: %s", path, after[path])
			}
			continue
		}
		untouched++
		if after[path] != value {
			t.Errorf("%s changed from %s to %s", path, value, after[path])
		}
	}
	if untouched < 20 {
		t.Errorf("only %d untouched values compared", untouched)
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("%s is new", path)
		}
	}
}

func assertPublicMetadata(t *testing.T, raw []byte, originalURL string, audio bool) {
	t.Helper()
	info, err := domain.ParseInfo(raw)
	if err != nil {
		t.Fatal(err)
	}
	mediatype, collection := "movies", "opensource_movies"
	if audio {
		mediatype, collection = "audio", "opensource_audio"
	}
	for chosen, want := range map[string]string{"": collection, "my_collection": "my_collection"} {
		meta := Build(info, BuildOptions{Today: today, Collection: chosen})
		if meta.Get("collection") != want || meta.Get("mediatype") != mediatype {
			t.Errorf("collection %q: got %s/%s, want %s/%s", chosen, meta.Get("collection"), meta.Get("mediatype"), want, mediatype)
		}
		if meta.Get("originalurl") != originalURL {
			t.Errorf("originalurl = %q, want %q", meta.Get("originalurl"), originalURL)
		}
		if found := leaks(fmt.Sprint(meta)); len(found) > 0 {
			t.Errorf("the item metadata contains %v", found)
		}
	}
}

// jsonLeaves maps the path of every string, number, boolean and null in doc to
// the bytes it is written with.
func jsonLeaves(t *testing.T, doc []byte) map[string]string {
	t.Helper()
	leaves := map[string]string{}
	var walk func(path string, raw json.RawMessage)
	walk = func(path string, raw json.RawMessage) {
		raw = bytes.TrimSpace(raw)
		switch raw[0] {
		case '{':
			var object map[string]json.RawMessage
			if err := json.Unmarshal(raw, &object); err != nil {
				t.Fatal(err)
			}
			for key, value := range object {
				walk(strings.TrimPrefix(path+"."+key, "."), value)
			}
		case '[':
			var list []json.RawMessage
			if err := json.Unmarshal(raw, &list); err != nil {
				t.Fatal(err)
			}
			for i, value := range list {
				walk(fmt.Sprintf("%s.%d", path, i), value)
			}
		default:
			leaves[path] = string(raw)
		}
	}
	walk("", doc)
	return leaves
}

// A direct link to a media file: yt-dlp's generic extractor takes the page
// address, the ID and the title from it. The ID, which is the last part of the
// link up to the last dot, names the public item and its files.
func directLinkInfo(t *testing.T, link, id string) []byte {
	t.Helper()
	file := strings.NewReplacer("?", "\uff1f", "/", "\u29f8").Replace(id) + ".mp4"
	raw, err := json.Marshal(map[string]any{
		"id": id, "display_id": id, "title": "clip", "extractor": "generic", "extractor_key": "Generic", "direct": true,
		"url": link, "webpage_url": link, "original_url": link, "webpage_url_domain": "cdn.example", "webpage_url_basename": "clip.mp4",
		"formats": []any{map[string]any{"url": link}}, "filename": "/home/alice/" + file, "_filename": "/home/alice/" + file,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The ID "clip" of this signed link is harmless, so only the links are cleaned.
func TestDirectSignedLinkLeaksNothing(t *testing.T) {
	const link = "https://cdn.example/dir/clip.mp4?expire=1765000000&oi=3405803785&uid=987654321&sig=TESTSECRET&quality=hd"
	raw := directLinkInfo(t, link, "clip")
	out, err := Scrub(raw)
	if err != nil {
		t.Fatal(err)
	}
	const page = "https://cdn.example/dir/clip.mp4?quality=hd"
	want := `{"_filename":"clip.mp4","direct":true,"display_id":"clip","extractor":"generic","extractor_key":"Generic",` +
		`"filename":"clip.mp4","formats":[{"url":""}],"id":"clip","original_url":"` + page + `","title":"clip","url":"",` +
		`"webpage_url":"` + page + `","webpage_url_basename":"clip.mp4","webpage_url_domain":"cdn.example"}`
	if string(out) != want {
		t.Errorf("out = %s\nwant  %s", out, want)
	}
	assertPublicMetadata(t, raw, page, false)
}

// An ID that repeats a private part of the link would publish it in the item
// identifier and the file names, where nothing can be removed any more, so the
// document must not be uploaded at all.
func TestScrubRefusesPrivateIDs(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef"
	tests := []struct {
		name, link, id string
		refused        bool
	}{
		{"signature and account", "http://h/dir/clip?expires=1765000000&sig=TESTSECRET&uid=987654321", "clip?expires=1765000000&sig=TESTSECRET&uid=987654321", true},
		{"token", "http://h/get?id=7&token=TESTSECRET", "get?id=7&token=TESTSECRET", true},
		{"address cut at its last dot", "http://h/clip.mp4?ip=203.0.113.9&uid=1", "clip.mp4?ip=203.0.113", true},
		{"address under an unknown name", "http://h/clip?cdn=203.0.113.9", "clip?cdn=203.0.113", true},
		{"signature with a slash", "http://h/clip?sig=TEST/SECRET%3D&uid=987654321", "SECRET=&uid=987654321", true},
		{"slash at the end", "http://h/clip?sig=TESTSECRET/", "clip?sig=TESTSECRET", true},
		{"session in the path", "http://h/ks/" + hash, hash, true},
		{"harmless query", "http://h/get?id=7", "get?id=7", false},
		{"cut before the query", "http://h/clip.mp4?sig=TESTSECRET", "clip", false},
		{"video ID named key", "http://h/embed?key=" + hash, "embed?key=" + hash, false},
		{"address in the file's own name", "http://h/logs/cam-192.0.2.4.mp4", "cam-192.0.2.4", false},
		{"ID from the page", "http://h/watch?v=abc&token=TESTSECRET", "abc", false},
		{"share ID", "http://h/clip?id=7&fbclid=IwAR0.TESTSECRET", "clip?id=7&fbclid=IwAR0", false},
		{"ID before a share ID", "http://youtu.be/aBcDeFgHiJk?si=TESTSECRET", "aBcDeFgHiJk", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Scrub(directLinkInfo(t, tt.link, tt.id))
			if !tt.refused {
				if err != nil {
					t.Errorf("Scrub() = %v, want no error", err)
				}
				return
			}
			if !errors.Is(err, domain.ErrUnsupportedURL) {
				t.Fatalf("Scrub() = %v, want ErrUnsupportedURL", err)
			}
			if found := leaks(err.Error()); len(found) > 0 || strings.Contains(err.Error(), tt.id) {
				t.Errorf("the error repeats the secret: %v", err)
			}
		})
	}
}

// yt-dlp keeps the last path segment of the link in webpage_url_basename.
func TestScrubBasenameOfSignedPath(t *testing.T) {
	const session = "ZGp1TESTSECRETa2Fs"
	for in, want := range map[string]string{
		`{"id":"1_a","webpage_url":"https://h/entry_id/1_a/ks/` + session + `/?x=1","webpage_url_basename":"` + session + `"}`: `{"id":"1_a","webpage_url":"https://h/entry_id/1_a/?x=1","webpage_url_basename":"1_a"}`,
		`{"id":"x","webpage_url":"https://h/watch?v=x","webpage_url_basename":"watch"}`:                                        `{"id":"x","webpage_url":"https://h/watch?v=x","webpage_url_basename":"watch"}`,
	} {
		out, err := Scrub([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != want {
			t.Errorf("out = %s\nwant  %s", out, want)
		}
	}
}
