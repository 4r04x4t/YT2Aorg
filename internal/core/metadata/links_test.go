package metadata

import (
	"strings"
	"testing"
	"time"
)

func TestIsTemporaryMedia(t *testing.T) {
	const (
		akamai = "https://vod-adaptive-ak.vimeocdn.com/exp=1796918215~acl=%2Fabc%2F%2A~hmac=0123456789abcdef/abc/playlist.m3u8"
		hash   = "0123456789abcdef0123456789abcdef"
		ks     = "ZGp1TESTSECRETa2FsdHVyYXNlc3Npb24tdXNlcjk4NzY1NDMyMQ"
	)
	tests := map[string]bool{
		"":                                       false,
		"https://cdn.example/v.mp4":              false,
		"https://cdn.example/a/1234567890/v.mp4": false,
		"https://cdn.example/v.mp4#t=5":          false,
		"https://d1m7jfoe9zdc1j.cloudfront.net/" + hash + "_channel_123_1700000000//chunked/index-dvr.m3u8": false,
		"https://comment.bilibili.com/62131.xml":                                                            false,
		"sq/2":                                                                                              false,
		"::bad url::":                                                                                       false,
		"https://evilgooglevideo.com/x":                                                                     false,
		"https://googlevideo.com.evil.example/x":                                                            false,
		"https://googlevideo.com/x":                                                                         true,
		"https://RR1---SN-x.GoogleVideo.com:443/videoplayback":                                              true,
		"//rr1.googlevideo.com/videoplayback":                                                               true,
		"rr1.googlevideo.com/videoplayback":                                                                 true,
		"https://h/x?a=1":                                                                                   true,
		"https://h/x?a=1&expire=2&lsig=3":                                                                   true,
		"https://h/x;expire=2;sig=3":                                                                        true,
		"sq/1?a=1":                                                                                          true,
		"https://user:pw@h/x.mp4":                                                                           true,
		akamai:                                                                                              true,
		strings.ReplaceAll(akamai, "=", "%3D"):                                                              true,
		"exp=1796918215~acl=*~hmac=0123/seg-1.ts":                                                           true,
		"https://h/hdntl=exp=1~acl=*~data=hdntl~hmac=01/s.ts":                                               true,
		"https://h/bcdn_token=HS256-x&expires=1/v.m3u8":                                                     true,
		"https://h/v/expire/1796918215/id/7/x.mpd":                                                          true,
		"https://h/v/ip/203.0.113.9/x.mpd":                                                                  true,
		"https://h/v/ip/3405803785/x.mpd":                                                                   true,
		"https://h/v/sig/AB12/x.mpd":                                                                        true,
		"https://h/" + hash + "/1796918215/v.mp4":                                                           true,
		"https://h/1796918215/" + hash + "/v.mp4":                                                           true,
		"https://h/1796918215-0x" + hash + "/v.mp4":                                                         true,
		"https://proxy.example/https%3A%2F%2Fh%2Fv%3Fsig%3Dabcd":                                            true,
		"https://h/p/1/playManifest/entryId/1_a/flavorId/1_b/ks/" + ks:                                      true,
		"https://h/video/ks/wichita.mp4":                                                                    false,
		"https://h/v/token/0123456789abcdef/x.mpd":                                                          true,
		"https://h/" + hash + "/6936a1c0/v.mp4":                                                             true,
		"https://h/0123456789-abcdefABCDEF_0123456789ab_cdefgh/6936a1c0/v.mp4":                              true,
		"https://h/" + hash + "/20240115/v.mp4":                                                             false,
		"https://h/0123456789abcdefABCDEF,1796918215/v.mp4":                                                 true,
		"https://h/key=0123456789abcdefABCDEF,end=1796918215,limit=3/v.mp4":                                 true,
		"https://proxy-005.example/sec(" + hash + ")/video/1.mp4":                                           true,
		"https://proxy-005.example/sec%28" + hash + "%29/video/1.mp4":                                       true,
		"https://h/eyJhbGciOiJIUzI1NiJ9.eyJpcCI6IjIwMy4wLjExMy45In0.c2lnbmF0dXJl/v.m3u8":                    true,
		"https://h/eyjafjallajokull-2010-eruption/v.mp4":                                                    false,
	}
	for in, want := range tests {
		if got := isTemporaryMedia(in); got != want {
			t.Errorf("isTemporaryMedia(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestCleanLink(t *testing.T) {
	tests := []struct {
		name, in, want string // an empty want means unchanged
	}{
		{"empty", "", ""},
		{"youtube", "https://www.youtube.com/watch?v=jNQXAC9IVRw&list=PLx&t=1m2s#top", ""},
		{"channel name after the slashes", "lbry://@lbry#3f/odysee#7", ""},
		{"youtube share ID", "https://youtu.be/jNQXAC9IVRw?si=AbCdEf012345&t=5", "https://youtu.be/jNQXAC9IVRw?t=5"},
		{"without scheme", "youtube.com/watch?v=x&si=abc", "youtube.com/watch?v=x"},
		{"handle", "https://www.youtube.com/@jawed", ""},
		{"thumbnail", "https://i.ytimg.com/vi/x/hq.jpg?sqp=-oaymwEm&rs=AOn4CLA9eLBatYv9WbkD4BbZ", ""},
		{"vimeo unlisted", "https://player.vimeo.com/video/76979871?h=8272103f6e", ""},
		{"bilibili part", "https://www.bilibili.com/video/BV1bK411W797?p=2&vd_source=0123456789abcdef&spm_id_from=333.1007",
			"https://www.bilibili.com/video/BV1bK411W797?p=2&spm_id_from=333.1007"},
		{"bilibili app share", "https://www.bilibili.com/video/BV1x?buvid=XY1&mid=987654321&p=1&share_session_id=ab-cd&unique_k=q",
			"https://www.bilibili.com/video/BV1x?p=1"},
		{"media ID alone", "https://site.example/watch?mid=123&user=bob&expires=never", ""},
		{"media ID with a share ID", "https://site.example/watch?mid=123&fbclid=IwAR0", "https://site.example/watch?mid=123"},
		{"bilibili device ID without a session", "https://www.bilibili.com/video/BV1x?buvid=XY1&mid=987654321&p=1", "https://www.bilibili.com/video/BV1x?p=1"},
		{"bilibili source ID without a session", "https://www.bilibili.com/video/BV1x?vd_source=abc&mid=987654321", "https://www.bilibili.com/video/BV1x"},
		{"bilibili account alone", "https://m.bilibili.com/video/BV1x?mid=987654321&p=1", "https://m.bilibili.com/video/BV1x?p=1"},
		{"bilibili list", "https://space.bilibili.com/50333369/channel/collectiondetail?sid=57445", ""},
		{"secure link", "https://h/v.mp4?md5=_e4Nc3iduzkWRm01TBBNYw&expires=2147483647&id=1", "https://h/v.mp4?id=1"},
		{"credentials with separators", "https://bob:p;a&s@h/v?id=1", "https://h/v?id=1"},
		{"credentials", "https://bob:pa@ss@site.example:8443/v?id=1", "https://site.example:8443/v?id=1"},
		{"signed page keeps its ID", "https://site.example/watch?v=1&token=abc&user=bob&expires=9&hl=en", "https://site.example/watch?v=1&hl=en"},
		{"signed page keeps its episode", "https://site.example/watch?s=1&e=5&token=abc", "https://site.example/watch?s=1&e=5"},
		{"first parameter dropped", "https://h/v?sig=a&x=1&y=2", "https://h/v?x=1&y=2"},
		{"all parameters dropped", "https://h/v?sig=a#t=5", "https://h/v#t=5"},
		{"fragment token", "https://h/cb#access_token=abc&t=5", "https://h/cb#t=5"},
		{"names in every spelling", "https://h/v?X-Amz-Signature=a&X-Amz-Date=b&Key-Pair-Id=c&userIp=d&authToken=e&OAuth=f&%73ig=g&id=1", "https://h/v?id=1"},
		{"value with separators", "https://h/v?token=a/b;c?d&id=1", "https://h/v?id=1"},
		{"author is not auth", "https://h/v?author=bob&authority=x&keyword=k", ""},
		{"short ambiguous values kept", "https://h/v?key=abc&s=cats&code=AB-12&session=42", ""},
		{"long search kept", "https://h/?s=a+long+search+for+cats", ""},
		{"key is the video's ID", "https://videocampus.sachsen.de/media/embed?key=fc99c527e4205b121cb7c74433469262", ""},
		{"s is the season's ID", "https://abema.tv/video/title/26-2mzbynr-cph?s=26-2mzbynr-cph_s40", ""},
		{"blogger's token is the video's ID", "https://www.blogger.com/video.g?token=AD6v5dzEe9hfcARr5Hlq1WTkYy6t-fXH3BBahVhGvVHe5szdEUBEloSEDSTA", ""},
		{"other blogger token", "https://www.blogger.com/feed?token=AD6v5dzEe9hfcARr5Hlq", "https://www.blogger.com/feed"},
		{"ambiguous values of a signed link", "https://h/v?id=1&key=0123456789abcdef0123&s=cats&sig=a", "https://h/v?id=1&s=cats"},
		{"ambiguous value with an expiry time", "https://h/v?st=_e4Nc3iduzkWRm01TBBNYw&e=1796918215&id=1", "https://h/v?id=1"},
		{"session, however named", "https://h/v?id=1&sid=0123456789abcdef0123&flashvars[session]=0123456789abcdef", "https://h/v?id=1"},
		{"kaltura session", "https://h/entry_id/1_a?wid=_1&flashvars[ks]=ZGp1TESTSECRETa2Fs&flashvars%5Bks%5D=ZGp1TESTSECRETa2Fs&flashvars[autoPlay]=true",
			"https://h/entry_id/1_a?wid=_1&flashvars[autoPlay]=true"},
		{"kaltura session in the path", "https://h/entryId/1_a/ks/ZGp1TESTSECRETa2Fs/v.mp4", "https://h/entryId/1_a/v.mp4"},
		{"session of an account", "https://h/v?id=1&user_session=7", "https://h/v?id=1"},
		{"decimal address", "https://h/v?id=1&oi=3405803785", "https://h/v?id=1"},
		{"signed path", "https://h/exp=1~acl=*~hmac=ab/v/1.mp4", "https://h/v/1.mp4"},
		{"address path", "https://h/v/ip/203.0.113.9/sig/AB/1.mp4", "https://h/v/1.mp4"},
		{"neighbouring address paths", "https://h/ip/ip/203.0.113.9/203.0.113.9/1", "https://h/1"},
		{"path words kept", "https://h/ip/shows/token/list/signature/collection", ""},
		{"user called sig", "https://soundcloud.com/sig/my-track", ""},
		{"clip of a user called sig", "https://www.twitch.tv/sig/clip/FunnyClip", ""},
		{"list of a user called hmac", "https://soundcloud.com/hmac/sets/best", ""},
		{"long titles of users with such names", "https://soundcloud.com/token/summer-mix-2024-vol-3/sig/summer-mix-2024-vol-3", ""},
		{"signature in the path", "https://h/v/sig/0123456789abcdef0123456789abcdef/1.mp4", "https://h/v/1.mp4"},
		{"path parameter", "https://h/watch;jsessionid=AB12?v=1", "https://h/watch?v=1"},
		{"encoded link with a secret", "https://h/r?to=https%3A%2F%2Fx%2Fv%3Fa%3D1%26token%3Dz&id=1", "https://h/r?id=1"},
		{"encoded link", "https://w.soundcloud.com/player/?url=https%3A%2F%2Fapi.soundcloud.com%2Ftracks%2F1&dnt=1", ""},
		{"yt-dlp smuggled data", "https://vimeo.com/1#__youtubedl_smuggle=%7B%22x%22%3A1%7D", "https://vimeo.com/1"},
		{"youtube media", "https://rr2---sn-qpbpu8-91qe.googlevideo.com/videoplayback?expire=1&ip=203.0.113.9", "https://googlevideo.com"},
		{"bad escapes", "https://h/100%/v?x=%zz&y=%", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := tt.want
			if want == "" {
				want = tt.in
			}
			got := cleanLink(tt.in)
			if got != want {
				t.Errorf("cleanLink(%q)\n got %q\nwant %q", tt.in, got, want)
			}
			if again := cleanLink(got); again != got {
				t.Errorf("cleanLink is not stable: %q, then %q", got, again)
			}
		})
	}
}

func TestPublicLinkKeepsTheHost(t *testing.T) {
	tests := map[string]string{
		"http://192.0.2.10:8080/v/203.0.113.9.mp4?via=203.0.113.9": "http://192.0.2.10:8080/v/0.0.0.0.mp4?via=0.0.0.0",
		"http://[2001:db8::1]/v?x=2001:db8::7":                     "http://[2001:db8::1]/v?x=::",
		"https://www.youtube.com/watch?v=jNQXAC9IVRw":              "https://www.youtube.com/watch?v=jNQXAC9IVRw",
		"https://bob@site.example/v?sig=a&x=1":                     "https://site.example/v?x=1",
	}
	for in, want := range tests {
		if got := publicLink(in); got != want {
			t.Errorf("publicLink(%q) = %q, want %q", in, got, want)
		}
	}
}

// Links in the text of the publisher stay as they are; links elsewhere are
// cleaned whatever their key is called.
func TestScrubLinksByKey(t *testing.T) {
	const link = "https://h.example/v?id=1&token=abc"
	in := `{"title":"` + link + `","description":"` + link + `","tags":["` + link + `"],"comments":[{"text":"` + link + `"}],` +
		`"webpage_url":"` + link + `","mirror":["` + link + `"],"series_id":"clip?id=1&token=abc",` +
		`"webpage_url_domain":"bob:pw@h.example:80","thumbnails":[{"url":"` + link + `"}],` +
		`"entries":[{"_type":"url","url":"` + link + `"},{"_type":"url_transparent","url":"` + link + `"},{"_type":"video","url":"` + link + `"}],"url":"` + link + `"}`
	out, err := Scrub([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	const clean = "https://h.example/v?id=1"
	want := `{"comments":[{"text":"` + link + `"}],"description":"` + link + `",` +
		`"entries":[{"_type":"url","url":"` + clean + `"},{"_type":"url_transparent","url":"` + clean + `"},{"_type":"video","url":""}],` +
		`"mirror":["` + clean + `"],"series_id":"clip?id=1","tags":["` + link + `"],"thumbnails":[{"url":"` + clean + `"}],"title":"` + link + `",` +
		`"url":"","webpage_url":"` + clean + `","webpage_url_domain":"h.example:80"}`
	if string(out) != want {
		t.Errorf("out = %s\nwant  %s", out, want)
	}
}

// A key may be the video's ID in a page link, but not in a link to an image.
func TestScrubAmbiguousKeys(t *testing.T) {
	const link = "https://h.example/v?id=1&key=0123456789abcdef0123456789abcdef"
	in := `{"original_url":"` + link + `","thumbnail":"` + link + `","thumbnails":[{"url":"` + link + `"}],"webpage_url":"` + link + `"}`
	out, err := Scrub([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	const clean = "https://h.example/v?id=1"
	want := `{"original_url":"` + link + `","thumbnail":"` + clean + `","thumbnails":[{"url":"` + clean + `"}],"webpage_url":"` + link + `"}`
	if string(out) != want {
		t.Errorf("out = %s\nwant  %s", out, want)
	}
}

func TestCleanLinkIsFastOnLongInput(t *testing.T) {
	inputs := map[string]string{
		"separators": "https://h/?" + strings.Repeat("&token=a;b", 10_000),
		"path pairs": "https://h/" + strings.Repeat("ip/", 10_000) + strings.Repeat("203.0.113.9/", 10_000),
		"escapes":    "https://h/?a=" + strings.Repeat("%25", 50_000) + "3F",
		"nested":     "https://h/?a=" + strings.Repeat("%3F%253F", 10_000),
		"depths":     "https://h/?a=" + escapesOfEveryDepth(150),
	}
	for name, in := range inputs {
		begin := time.Now()
		cleanLink(in)
		if d := time.Since(begin); d > 5*time.Second {
			t.Errorf("%s: cleanLink took %v for %d bytes", name, d, len(in))
		}
	}
}

// escapesOfEveryDepth returns separators that are percent-encoded once, twice
// and so on up to depth times.
func escapesOfEveryDepth(depth int) string {
	var b strings.Builder
	for n := range depth {
		b.WriteString("%" + strings.Repeat("25", n) + "3Fsig=a")
	}
	return b.String()
}
