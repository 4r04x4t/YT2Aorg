package supportbundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Everything here is invented.
const (
	accessKey = "AKfake1access"
	secretKey = "s3cr+t/fake=2" // #nosec G101 -- invented
	botToken  = "7000000001:AAfakefakefakefakefakefakefakefake_-1"
	cookie    = "SIDfakecookie99"
	mail      = "somebody.private@mail.example.org"
	title     = `My "holiday" video`
	chat      = int64(-1009876543)
)

func testScrubber() *Scrubber {
	return NewScrubber(Known{
		Secrets: []string{accessKey, secretKey, botToken, cookie, "ab", ""},
		Private: []string{title, "https://www.youtube.com/watch?v=PRIVATEvid0", "my_collection", "x"},
		Numbers: []int64{chat, 0, 424242},
	})
}

func TestScrubberRemovesEverySpellingOfASecret(t *testing.T) {
	t.Parallel()

	for _, secret := range []string{accessKey, secretKey, botToken, cookie} {
		for _, form := range []string{
			secret, url.QueryEscape(secret), url.PathEscape(secret), base64.StdEncoding.EncodeToString([]byte(secret)),
			hex.EncodeToString([]byte(secret)),
		} {
			s := testScrubber()
			out := s.Text("before " + form + " after")
			if strings.Contains(out, form) || !strings.HasPrefix(out, "before ") || s.Removed == 0 {
				t.Errorf("%q became %q", form, out)
			}
			if s.Leak(out) != "" || s.Leak("x"+form+"y") == "" {
				t.Errorf("the search does not know %q", form)
			}
		}
	}
}

// Patterns catch what nobody knows, such as the key of an earlier time.
func TestScrubberRemovesWhatLooksPrivate(t *testing.T) {
	t.Parallel()

	for text, gone := range map[string]string{
		"authorization: LOW oldkey:oldsecret":                        "oldkey",
		`password="hunter22" next`:                                   "hunter22",
		"bot 123456789:AAolderolderolderolderolderolder is off":      "older",
		"write to " + mail + " please":                               "somebody",
		"GET https://user:pw@s3.example.org/item/file.mkv?sig=1 503": "item",
		"cookie: a=b; c=d":                                           "c=d",
		"open /home/kovacs/data: denied":                             "kovacs",
		"ERROR: [youtube] dQw4w9WgXcQ: Video unavailable":            "dQw4w9WgXcQ",
		"item youtube-dQw4w9WgXcQ exists":                            "dQw4w9WgXcQ",
		"from 203.0.113.77 port 22":                                  "203.0",
		"from 2001:db8:0:1::7 port 22":                               "db8",
		"chat 5551234567 wrote":                                      "5551234567",
		"key Zx9abcDEF0123456789abcdefGHI used":                      "Zx9abc",
		"user 424242 asked":                                          "424242",
	} {
		s := testScrubber()
		if out := s.Text(text); strings.Contains(out, gone) || s.Removed == 0 {
			t.Errorf("%q became %q", text, out)
		}
	}
	if out := testScrubber().Figures("MemoryPeak=18900000000 user 424242"); out != "MemoryPeak=18900000000 user <number>" {
		t.Errorf("figures: %q", out)
	}
	const keep = "job 0123456789abcdef0123456789abcdef failed after 3 tries: 503 Slow Down on 127.0.0.1:8091 at 12:30:06 /var/lib/yt2aorg/work"
	if out := testScrubber().Text(keep); out != keep {
		t.Errorf("useful words are gone: %q", out)
	}
}

func TestLogKeepsOnlyKnownFields(t *testing.T) {
	t.Parallel()

	const line = `2026-12-25T12:54:05+0000 yt2aorg[812]: time=2026-12-25T12:54:05.000Z level=WARN ` +
		`msg="archive.org is overloaded, the upload waits" url=https://s3.us.archive.org/thing status=503 code=SlowDown ` +
		`bytes=18900000000 later="My new field" error="My \"holiday\" video: refused"`
	out := testScrubber().Log(line + "\n")
	for _, want := range []string{
		"2026-12-25T12:54:05+0000 yt2aorg[812]: time=2026-12-25T12:54:05.000Z", `msg="archive.org is overloaded`, `url="<left out>"`,
		"status=503 code=SlowDown", "bytes=18900000000", `later="<left out>"`, `error="<private>: refused"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in\n%s", want, out)
		}
	}
	json := testScrubber().Log(`{"time":"2026-12-25T12:54:05Z","level":"INFO","msg":"done","path":"/srv/x","bytes":12345678901}` + "\n")
	if !strings.Contains(json, `"path":"<left out>"`) || !strings.Contains(json, `"bytes":"12345678901"`) {
		t.Errorf("json: %s", json)
	}
	free := testScrubber().Log("yt2aorg.service: Main process exited, code=exited, status=1/FAILURE\nData: \x1b[31m" + accessKey + "\ntime=broken level=\"x\n{no json\n")
	if !strings.Contains(free, "status=1/FAILURE") || strings.Contains(free, accessKey) || strings.Contains(free, "\x1b") || strings.Count(free, "\n") != 4 {
		t.Errorf("free text: %q", free)
	}
}

func TestUnitKeepsOnlyKnownVariables(t *testing.T) {
	t.Parallel()

	out := testScrubber().Unit(`[Service]
Environment=YT2AORG_HOME=/var/lib/yt2aorg "MY_PLAIN=short words" OTHER=zz
SetCredential=thing:zz
ExecStart=/usr/local/bin/yt2aorg serve
`)
	want := `[Service]
Environment=YT2AORG_HOME=/var/lib/yt2aorg MY_PLAIN=<left out> OTHER=<left out>
SetCredential=<left out>
ExecStart=/usr/local/bin/yt2aorg serve
`
	if out != want {
		t.Errorf("got\n%s", out)
	}
}

func TestPackRefusesABundleThatHoldsASecret(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	s := testScrubber()
	for _, bad := range []string{accessKey, title, "chat 1009876543"} {
		bundle, err := Pack([]Part{{"ok.txt", "fine"}, {"journal.log", "oops " + bad}}, s, now)
		if !errors.Is(err, ErrLeak) || bundle != nil || !strings.Contains(err.Error(), "journal.log") {
			t.Errorf("%q: %v", bad, err)
		}
		if err != nil && strings.Contains(err.Error(), bad) {
			t.Errorf("the error repeats the secret: %v", err)
		}
	}
	bundle, err := Pack([]Part{{"state.txt", "3 jobs, " + markSecret}}, s, now)
	if err != nil {
		t.Fatal(err)
	}
	compressed, err := gzip.NewReader(bytes.NewReader(bundle))
	if err != nil {
		t.Fatal(err)
	}
	archive := tar.NewReader(compressed)
	header, err := archive.Next()
	content, readErr := io.ReadAll(archive)
	if err != nil || readErr != nil || header.Name != "yt2aorg-support/state.txt" || string(content) != "3 jobs, <secret>" {
		t.Errorf("%+v %q %v %v", header, content, err, readErr)
	}
}

func TestReadPartsTakesOnlyWhatIsWanted(t *testing.T) {
	t.Parallel()

	var in bytes.Buffer
	archive := tar.NewWriter(&in)
	for name, content := range map[string]string{
		"./journal.log": "one\ntwo\n", "./telegram-token": "x", "../unit.txt": "y",
		"big.txt": strings.Repeat("0123456789\n", maxPart/11+5) + "the end",
	} {
		if err := errors.Join(archive.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(content))}),
			func() error { _, err := io.WriteString(archive, content); return err }()); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(archive.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "unit.txt", Linkname: "/etc/shadow"}), archive.Close()); err != nil {
		t.Fatal(err)
	}
	parts, err := ReadParts(&in, "journal.log", "unit.txt", "big.txt")
	if err != nil || len(parts) != 2 || parts["journal.log"] != "one\ntwo\n" {
		t.Fatalf("%d parts, %v", len(parts), err)
	}
	if big := parts["big.txt"]; len(big) > maxPart+100 || !strings.HasSuffix(big, "the end") || !strings.HasPrefix(big, "(the beginning was cut off)\n0") {
		t.Errorf("big part: %d bytes", len(big))
	}
	if _, err := ReadParts(strings.NewReader("this is no tar file at all, but it is long enough"), "x"); err == nil {
		t.Error("rubbish was accepted")
	}
}
