package metadata

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestScrubStrings(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"ip query parameter", "https://r1.googlevideo.com/videoplayback?expire=1&ip=198.51.100.23&id=o", "https://r1.googlevideo.com/videoplayback?expire=1&ip=0.0.0.0&id=o"},
		{"ip first query parameter", "https://x/v?ip=198.51.100.23", "https://x/v?ip=0.0.0.0"},
		{"ip path segment", "https://manifest.googlevideo.com/api/manifest/hls/ip/198.51.100.23/ipbits/0/x", "https://manifest.googlevideo.com/api/manifest/hls/ip/0.0.0.0/ipbits/0/x"},
		{"ip encoded once", "url=https%3A%2F%2Fx%2Fv%3Fa%3D1%26ip%3D198.51.100.23%26b%3D2", "url=https%3A%2F%2Fx%2Fv%3Fa%3D1%26ip%3D0.0.0.0%26b%3D2"},
		{"ip encoded twice", "a%253D1%2526ip%253D198.51.100.23%2526b", "a%253D1%2526ip%253D0.0.0.0%2526b"},
		{"ipv6 query parameter", "https://x/v?ip=2001:db8:85a3::8a2e:370:7334&id=1", "https://x/v?ip=::&id=1"},
		{"ipv6 percent-encoded", "https://x/v?ip=2001%3Adb8%3A%3A1&id=1", "https://x/v?ip=%3A%3A&id=1"},
		{"ipv6 double-encoded", "v%3Fip%253D2001%253Adb8%253A%253A1%2526", "v%3Fip%253D%253A%253A%2526"},
		{"ipv6 path segment", "/ip/2001:db8::1/ipbits/0", "/ip/::/ipbits/0"},
		{"ip v4 followed by letters", "?ip=198.51.100.23abc", "?ip=0.0.0.0abc"},
		{"literal ipv4 in text", "Server at 192.0.2.10 answered.", "Server at 0.0.0.0 answered."},
		{"literal ipv4 in URL host", "http://192.0.2.10:8080/x", "http://0.0.0.0:8080/x"},
		{"literal ipv6 in brackets", "http://[2001:db8::2]:80/", "http://[::]:80/"},
		{"literal ipv6 in text", "from 2001:db8::3 today", "from :: today"},
		{"v4-mapped ipv6", "addr ::ffff:192.0.2.1 end", "addr :: end"},
		{"ipv6 with trailing dot", "addr 2001:db8::4.", "addr ::."},
		{"not an ip param value", "fvip=5&mip=x", "fvip=5&mip=x"},
		{"browser version kept", "Mozilla/5.0 (X11) Chrome/146.0.0.0 Safari/537.36", "Mozilla/5.0 (X11) Chrome/146.0.0.0 Safari/537.36"},
		{"product token at start kept", "Chrome/146.0.0.0", "Chrome/146.0.0.0"},
		{"codec string kept", "vp09.00.40.08", "vp09.00.40.08"},
		{"leading zeros kept", "av01.0.08.08 08.0.110.05", "av01.0.08.08 08.0.110.05"},
		{"five-part version kept", "1.2.3.4.5", "1.2.3.4.5"},
		{"invalid octet kept", "999.1.1.1", "999.1.1.1"},
		{"version after letter kept", "v1.2.3.4", "v1.2.3.4"},
		{"cpp scope kept", "std::map and a::b", "std::map and a::b"},
		{"time kept", "10:20:30 and 1:2", "10:20:30 and 1:2"},
		{"mac address kept", "aa:bb:cc:dd:ee:ff", "aa:bb:cc:dd:ee:ff"},
		{"ipv6 after word and colon", "ip:2001:db8::7", "ip:::"},
		{"ipv6 after IPv6 label", "IPv6:2001:db8::7 x", "IPv6::: x"},
		{"ipv6 after key with underscore", "client_ip:2001:db8::7", "client_ip:::"},
		{"ipv6 after long hex word", "deadbeef:2001:db8::7", "deadbeef:::"},
		{"ipv6 with trailing colon", "addr 2001:db8::7: refused", "addr ::: refused"},
		{"ipv6 param with trailing colon", "ip=2001:db8::7:", "ip=:::"},
		{"hex-letter prefix is itself an ipv6 address", "a:2001:db8::7 b", ":: b"},
		{"ipv4 after non-product word", "via proxy/203.0.113.9", "via proxy/0.0.0.0"},
		{"ipv4 after word slash at start", "Server/203.0.113.9", "Server/0.0.0.0"},
		{"ipv4 after underscore", "Server_203.0.113.9", "Server_0.0.0.0"},
		{"ipv4 before underscore", "203.0.113.9_x", "0.0.0.0_x"},
		{"ip path segment at start", "ip/203.0.113.9/x", "ip/0.0.0.0/x"},
		{"ip path segment after space", "x ip/203.0.113.9", "x ip/0.0.0.0"},
		{"zero-padded ip param", "ip=203.0.113.009&x", "ip=0.0.0.0&x"},
		{"zero-padded ip path segment", "/ip/010.000.113.009/", "/ip/0.0.0.0/"},
		{"zero-padded ip param bad octet kept", "ip=203.0.113.256", "ip=203.0.113.256"},
		{"product version x.y.0.0 kept", "Edg/120.4.0.0 x", "Edg/120.4.0.0 x"},
		{"ipv6 trailing colon at end", "2001:db8::7:", ":::"},
		{"two ipv6 after colons", "a:2001:db8::1 ip:2001:db8::2:", ":: ip:" + ":::"},
		{"nine-group run scrubs the longest address", "1:2:3:4:5:6:7:8:9", ":::9"},
		{"encoded colon before ipv6", "x%3A2001%3Adb8%3A%3A7", "x%3A%3A%3A"},
		{"ipv4 after encoded quote", "%22user_ip%22%3A%22203.0.113.9%22%2C", "%22user_ip%22%3A%220.0.0.0%22%2C"},
		{"ipv4 after encoded slash", "u=http%3A%2F%2F203.0.113.9%2Fv.mp4", "u=http%3A%2F%2F0.0.0.0%2Fv.mp4"},
		{"two-digit octet after encoded quote", "%22ip%22%3A%2293.184.216.34%22", "%22ip%22%3A%220.0.0.0%22"},
		{"three-digit run after escape", "%2212.33.44.55", "%220.0.0.0"},
		{"ipv4 after double-encoded quote", "%2522203.0.113.9%2522", "%25220.0.0.0%2522"},
		{"two-digit octet after double-encoded quote", "%252293.184.216.34%2522", "%25220.0.0.0%2522"},
		{"ipv4 after three encodings", "%25252F203.0.113.9%25252F", "%25252F0.0.0.0%25252F"},
		{"ipv4 with encoded dots", "a=203%2E0%2e113%252E9&b", "a=0.0.0.0&b"},
		{"ip parameter with encoded dots", "ip=203%2E0%2E113%2E9&b", "ip=0.0.0.0&b"},
		{"ip parameter three encodings", "ip%25253D203.0.113.9%252526", "ip%25253D0.0.0.0%252526"},
		{"ip encoded path segment", "%2Fip%2F203.0.113.9%2Fx", "%2Fip%2F0.0.0.0%2Fx"},
		{"plain percent sign before ipv4", "5%.203.0.113.9 or %12.34.56.78", "5%.203.0.113.9 or %0.0.0.0"},
		{"scrubbed address after escape is stable", "%220.0.0.0%22", "%220.0.0.0%22"},
		{"encoded browser version kept", "ua=Mozilla%2F5.0%20Chrome%2F146.0.0.0%20x", "ua=Mozilla%2F5.0%20Chrome%2F146.0.0.0%20x"},
		{"encoded version kept", "v%2E1.2.3.4.5", "v%2E1.2.3.4.5"},
		{"ipv6 after encoded quote", "%222001%3Adb8%3A85a3%3A%3A7%22", "%22%3A%3A%22"},
		{"ipv6 after encoded slash", "%2F2001:db8::7%2F", "%2F::%2F"},
		{"ipv6 in encoded brackets", "http%3A%2F%2F%5B2001%3Adb8%3A%3A7%5D%2F", "http%3A%2F%2F%5B%3A%3A%5D%2F"},
		{"ipv6 after double-encoded quote", "%25222001%253Adb8%253A%253A7%2522", "%2522%253A%253A%2522"},
		{"decimal ip parameter", "v?a=1&ip=3405803785&b=2", "v?a=1&ip=0.0.0.0&b=2"},
		{"hexadecimal ip parameter", "client_ip=0xCB007109", "client_ip=0.0.0.0"},
		{"decimal ip encoded", "%26oi%3D3405803785%26mid", "%26oi%3D0.0.0.0%26mid"},
		{"decimal ip path segment", "/ip/3405803785/x", "/ip/0.0.0.0/x"},
		{"number after other name kept", "clip=3405803785 zip/3405803785", "clip=3405803785 zip/3405803785"},
		{"small or huge number kept", "ip=12345678 ip=9999999999", "ip=12345678 ip=9999999999"},
		{"no ip", "plain text", "plain text"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := scrubString(tt.in); got != tt.want {
				t.Errorf("scrubString(%q)\n got %q\nwant %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestScrubLongColonRunIsLinear(t *testing.T) {
	in := strings.Repeat("1:", 20_000) + strings.Repeat(":", 20_000)
	begin := time.Now()
	out := scrubString(in)
	if d := time.Since(begin); d > 5*time.Second {
		t.Fatalf("scrubString took %v on a %d-byte run", d, len(in))
	}
	if len(out) >= len(in) {
		t.Errorf("no address scrubbed in the run")
	}
}

func TestScrubDocument(t *testing.T) {
	in := `{
		"id": "x",
		"view_count": 12345678901234567890,
		"ratio": 1.50,
		"title": "a <b> & c",
		"http_headers": {"User-Agent": "UA", "Cookie": "SID=secret", "cookie": "x"},
		"formats": [{"url": "https://h/v?ip=192.0.2.7", "http_headers": {"Cookie": "SID=secret", "Accept": "*/*"}, "cookies": "SID=secret"}],
		"cookies": "SID=secret",
		"filename": "/home/alice/Videos/x.webm",
		"_filename": "C:\\Users\\alice\\x.webm",
		"filepath": "relative/x.webm",
		"infojson_filename": "~/dl/x.info.json",
		"__finaldir": "/home/alice/Videos",
		"__files_to_move": {"/tmp/alice/x.en.vtt": "/home/alice/Videos/x.en.vtt"},
		"requested_downloads": [{"filepath": "/home/alice/Videos/x.webm", "__files_to_move": ["/home/alice/a.vtt", 3]}],
		"thumbnails": [{"filepath": 7}],
		"other": null
	}`
	out, err := Scrub([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret", "alice", "192.0.2.7", "Cookie", "cookie\""} {
		if bytes.Contains(out, []byte(secret)) {
			t.Errorf("output contains %q: %s", secret, out)
		}
	}
	var got map[string]any
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	if err := dec.Decode(&got); err != nil {
		t.Fatal(err)
	}
	checks := map[string]any{
		"view_count":        json.Number("12345678901234567890"),
		"ratio":             json.Number("1.50"),
		"title":             "a <b> & c",
		"http_headers":      map[string]any{"User-Agent": "UA"},
		"filename":          "x.webm",
		"_filename":         "x.webm",
		"filepath":          "relative/x.webm",
		"infojson_filename": "x.info.json",
		"__finaldir":        "Videos",
		"__files_to_move":   map[string]any{"x.en.vtt": "x.en.vtt"},
		"requested_downloads": []any{map[string]any{
			"filepath":        "x.webm",
			"__files_to_move": []any{"a.vtt", json.Number("3")},
		}},
		"thumbnails": []any{map[string]any{"filepath": json.Number("7")}},
		"other":      nil,
	}
	for k, want := range checks {
		if !reflect.DeepEqual(got[k], want) {
			t.Errorf("%s = %#v, want %#v", k, got[k], want)
		}
	}
	if _, ok := got["cookies"]; ok {
		t.Error("cookies key kept")
	}
	if !bytes.Contains(out, []byte(`"a <b> & c"`)) {
		t.Errorf("HTML characters must not be escaped: %s", out)
	}
}

func TestScrubInvalid(t *testing.T) {
	for _, in := range []string{``, `{`, `{"a":1} x`} {
		if _, err := Scrub([]byte(in)); !errors.Is(err, domain.ErrInvalidInfo) {
			t.Errorf("Scrub(%q) err = %v, want ErrInvalidInfo", in, err)
		}
	}
}

func TestScrubNonObjectDocument(t *testing.T) {
	out, err := Scrub([]byte(`["192.0.2.1", 1]`))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `["0.0.0.0",1]` {
		t.Errorf("out = %s", out)
	}
}

// quadRE finds dotted quads; ipParamRE finds ip= / /ip/ values in any encoding.
var (
	quadRE    = regexp.MustCompile(`(?:^|[^0-9.])((?:[0-9]{1,3}\.){3}[0-9]{1,3})(?:[^0-9]|$)`)
	ipParamRE = regexp.MustCompile(`(?i)(?:[?&/]|%26|%3F|%2526|%253F)ip(?:=|%3D|%253D|/)([^&/%"]*)`)
)

// assertNoIP fails when doc holds an IPv4 address other than 0.0.0.0 (or a
// browser version such as Chrome/146.0.0.0) or a non-scrubbed ip= value.
func assertNoIP(t *testing.T, doc []byte) {
	t.Helper()
	for _, m := range quadRE.FindAllSubmatch(doc, -1) {
		ip := string(m[1])
		if _, err := netip.ParseAddr(ip); err != nil {
			continue // not an address, e.g. the codec "vp09.00.10.08"
		}
		if ip != "0.0.0.0" && !strings.HasSuffix(ip, ".0.0.0") {
			t.Errorf("scrubbed document still contains IPv4 %q", ip)
		}
	}
	for _, m := range ipParamRE.FindAllSubmatch(doc, -1) {
		if v := string(m[1]); v != "0.0.0.0" && v != "::" && v != "" {
			t.Errorf("ip parameter value %q left", v)
		}
	}
	decoded := strings.NewReplacer("%253D", "=", "%3D", "=", "%253A", ":", "%3A", ":").Replace(string(doc))
	for _, run := range v6RunRE.FindAllString(decoded, -1) {
		parts := strings.Split(run, ":")
		for i := range parts {
			for j := i + 1; j <= len(parts); j++ {
				cand := strings.Join(parts[i:j], ":")
				if addr, err := netip.ParseAddr(cand); err == nil && addr.Is6() && cand != "::" {
					t.Errorf("scrubbed document still contains IPv6 %q", cand)
				}
			}
		}
	}
}

// v6RunRE finds runs of hex digits, dots and colons with at least two colons.
var v6RunRE = regexp.MustCompile(`(?i)[0-9a-f.:]*:[0-9a-f.:]*:[0-9a-f.:]*`)

func TestScrubRealInfoJSON(t *testing.T) {
	path := filepath.Join("testdata", "youtube-jNQXAC9IVRw.info.json")
	raw, err := os.ReadFile(path) // #nosec G304 -- test fixture path
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("203.0.113.7")) {
		t.Fatal("fixture should contain the documentation address to scrub")
	}
	out, err := Scrub(raw)
	if err != nil {
		t.Fatal(err)
	}
	assertNoIP(t, out)

	// The same document fetched over IPv6 is scrubbed as well.
	out6, err := Scrub(bytes.ReplaceAll(raw, []byte("203.0.113.7"), []byte("2001:db8::7")))
	if err != nil {
		t.Fatal(err)
	}
	assertNoIP(t, out6)
	if bytes.Contains(out6, []byte("2001:db8")) {
		t.Error("IPv6 address left in the scrubbed document")
	}

	// Signed media URLs, which work as bearer links until they expire, are gone.
	for _, signed := range []string{"googlevideo.com", "mn=sn-", "/expire/", "expire=", "signature=", "/sig/"} {
		if bytes.Contains(out, []byte(signed)) {
			t.Errorf("scrubbed document still contains %q", signed)
		}
	}

	// Apart from the address and the signed URLs, the document is unchanged.
	expected := bytes.ReplaceAll(raw, []byte("203.0.113.7"), []byte("0.0.0.0"))
	var want, got any
	if err := json.Unmarshal(expected, &want); err != nil {
		t.Fatal(err)
	}
	if n := blankSignedURLs(want); n != 29 {
		t.Errorf("fixture holds %d signed URLs, want 29", n)
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Error("scrubbed document differs beyond the IP address and the signed URLs")
	}

	// The scrubbed document is still a valid info.json.
	if _, err := domain.ParseInfo(out); err != nil {
		t.Errorf("ParseInfo(scrubbed) = %v", err)
	}
}

// blankSignedURLs empties, in place, the url and manifest_url values that are
// signed YouTube media or subtitle links, and returns how many it emptied.
func blankSignedURLs(v any) int {
	n := 0
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			s, ok := x.(string)
			if (k == "url" || k == "manifest_url") && ok &&
				(strings.Contains(s, "googlevideo.com") || (strings.Contains(s, "expire=") && strings.Contains(s, "signature="))) {
				v[k] = ""
				n++
				continue
			}
			n += blankSignedURLs(x)
		}
	case []any:
		for _, x := range v {
			n += blankSignedURLs(x)
		}
	}
	return n
}

func TestScrubIsStable(t *testing.T) {
	in := []byte(`{"b":1,"a":{"d":2,"c":3}}`)
	first, err := Scrub(in)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Scrub(first)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != `{"a":{"c":3,"d":2},"b":1}` || !bytes.Equal(first, second) {
		t.Errorf("first %s, second %s", first, second)
	}
}

func TestScrubUnusualShapes(t *testing.T) {
	in := `{"http_headers":"Cookie: x 192.0.2.1","formats":[{"http_headers":["Cookie: x"]}],"__files_to_move":true,"n":-0}`
	out, err := Scrub([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"__files_to_move":true,"formats":[{}],"n":-0}`
	if string(out) != want {
		t.Errorf("out = %s, want %s", out, want)
	}
}

// Extractors send access tokens and passwords in headers of any name, so only
// known harmless headers are published.
func TestScrubRequestHeaders(t *testing.T) {
	in := `{
		"http_headers": {"User-Agent": "UA", "ACCEPT": "*/*", "Accept-Language": "en", "Accept-Encoding": "gzip",
			"Sec-Fetch-Mode": "navigate", "authorization": "Bearer secret", "Proxy-Authorization": "secret",
			"x-peertube-video-password": "secret", "Set-Cookie": "secret", "X-Forwarded-For": "secret",
			"Referer": "https://example.com/?token=secret"},
		"formats": [{"HTTP_Headers": {"USER-AGENT": "UA", "Accept": {"token": "secret"}, "X-Key": "secret"}}]
	}`
	out, err := Scrub([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"formats":[{"HTTP_Headers":{"USER-AGENT":"UA"}}],"http_headers":{"ACCEPT":"*/*",` +
		`"Accept-Encoding":"gzip","Accept-Language":"en","Sec-Fetch-Mode":"navigate","User-Agent":"UA"}}`
	if string(out) != want {
		t.Errorf("out = %s\nwant  %s", out, want)
	}
}

// Parts of a download request authorize it and are removed with the cookies.
func TestScrubRequestParts(t *testing.T) {
	in := `{"cookies":"a=secret","formats":[{"format_id":"1","Cookies":"a=secret","extra_param_to_segment_url":"hdntl=secret",
		"extra_param_to_key_url":"k=secret","request_data":{"token":"secret"},"rtmp_conn":["S:secret"],
		"hls_media_playlist_data":"#EXTM3U\nhttps://cdn.example/s.ts?t=secret","hls_aes":{"uri":"https://cdn.example/key?t=secret","iv":"0x1"},
		"downloader_options":{"ws_url":"wss://a.example/?audience_token=secret","http_chunk_size":10485760}}]}`
	out, err := Scrub([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"formats":[{"downloader_options":{"http_chunk_size":10485760},"format_id":"1","hls_aes":{"iv":"0x1","uri":""}}]}`
	if string(out) != want {
		t.Errorf("out = %s\nwant  %s", out, want)
	}
}

func TestScrubSignedMediaURLs(t *testing.T) {
	in := `{
		"url": "https://rr1---sn-abc.googlevideo.com/videoplayback?id=1",
		"webpage_url": "https://www.youtube.com/watch?v=x",
		"thumbnail": "https://i.ytimg.com/vi/x/hq.jpg?sqp=a&rs=b",
		"formats": [
			{"url": "https://cdn.example/v.mp4?expire=1&sig=abc", "manifest_url": "https://manifest.googlevideo.com/api/manifest/dash/expire/1/sig/2",
			 "fragment_base_url": "https://cdn.example/base/?Expire=1&LSig=z",
			 "fragments": [{"url": "https://cdn.example/f1?expire=1&signature=s", "path": "sq/1?expire=1&sig=s", "duration": 5}, {"path": "sq/2"}, "x", {"url": 3}]},
			{"url": "https://cdn.example/v.mp4?sig=only", "manifest_url": "https://cdn.example/m.m3u8?expire=1",
			 "fragments": [{"url": "https://cdn.example/f1?nosig=1&expire=2"}]},
			{"url": "https://notgooglevideo.com/v", "fragment_base_url": "::bad url::", "path": "/x?expire=1&sig=y"}
		],
		"fragments": "not a list",
		"subtitles": {"en": [{"url": "https://www.youtube.com/api/timedtext?v=x&expire=1&signature=s", "ext": "vtt"}]}
	}`
	out, err := Scrub([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"url":         "",
		"webpage_url": "https://www.youtube.com/watch?v=x",
		"thumbnail":   "https://i.ytimg.com/vi/x/hq.jpg?sqp=a&rs=b",
		"formats": []any{
			map[string]any{"url": "", "manifest_url": "", "fragment_base_url": "",
				"fragments": []any{map[string]any{"url": "", "path": "", "duration": 5.0}, map[string]any{"path": "sq/2"}, "x", map[string]any{"url": 3.0}}},
			map[string]any{"url": "", "manifest_url": "", "fragments": []any{map[string]any{"url": ""}}},
			map[string]any{"url": "https://notgooglevideo.com/v", "fragment_base_url": "::bad url::", "path": ""},
		},
		"fragments": "not a list",
		"subtitles": map[string]any{"en": []any{map[string]any{"url": "", "ext": "vtt"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Scrub =\n%s\nwant\n%#v", out, want)
	}
}
