package livechat

import (
	"archive/zip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// piece is a part of a Twitch message: text, or an emote with an ID.
type piece struct{ text, emote string }

// twitchLine is one message as Twitch sends it.
func twitchLine(t testing.TB, login, name string, second int, pieces ...piece) string {
	t.Helper()
	var fragments []any
	for _, p := range pieces {
		fragment := map[string]any{"text": p.text, "emote": nil, "__typename": "VideoCommentMessageFragment"}
		if p.emote != "" {
			fragment["emote"] = map[string]any{"id": p.emote + ";0;4", "emoteID": p.emote, "from": 0}
		}
		fragments = append(fragments, fragment)
	}
	var commenter any
	if login != "" {
		commenter = map[string]any{"id": "7", "login": login, "displayName": name}
	}
	line, err := json.Marshal(map[string]any{"cursor": "c", "node": map[string]any{
		"id": fmt.Sprint(login, second), "commenter": commenter, "contentOffsetSeconds": second, "createdAt": "2026-12-16T19:04:45.862Z",
		"message": map[string]any{"fragments": fragments, "userColor": "#00FF7F", "userBadges": []any{
			map[string]any{"setID": "moderator", "version": "1"}, map[string]any{"setID": "subscriber", "version": "12"},
			map[string]any{"setID": "odd", "version": "x"}, map[string]any{"setID": "", "version": "2"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return string(line)
}

func TestParseTwitchChat(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ line, author, text string }{
		"plain":            {twitchLine(t, "exampleviewer", "ExampleViewer", 3723, piece{"hello", ""}), "ExampleViewer", "hello"},
		"another alphabet": {twitchLine(t, "exampleviewer", "例の視聴者", 3723, piece{"hello", ""}), "例の視聴者 (exampleviewer)", "hello"},
		"no display name":  {twitchLine(t, "exampleviewer", "", 3723, piece{"hello", ""}), "exampleviewer", "hello"},
		"deleted author":   {twitchLine(t, "", "", 3723, piece{"hello", ""}), "?", "hello"},
		"emotes":           {twitchLine(t, "a", "A", 3723, piece{"well ", ""}, piece{"Kappa", "25"}, piece{" !", ""}), "A", "well Kappa !"},
		"nothing written":  {twitchLine(t, "a", "A", 3723), "A", ""},
	} {
		messages, err := Parse([]byte(test.line))
		if err != nil || len(messages) != 1 {
			t.Fatalf("%s: %+v, %v", name, messages, err)
		}
		m := messages[0]
		if m.Author != test.author || m.Text != test.text || m.Offset != 3723*time.Second || m.AvatarURL != "" || m.ChannelID != "" ||
			!slices.Equal(m.Badges, []string{"moderator", "subscriber 12", "odd"}) {
			t.Errorf("%s: %+v", name, m)
		}
	}
	for name, line := range map[string]string{"no message": `{"cursor":"c","node":null}`, "nothing": `{"cursor":"c"}`} {
		if messages, err := Parse([]byte(line)); err != nil || len(messages) != 0 {
			t.Errorf("%s: %+v, %v", name, messages, err)
		}
	}
	if _, err := Parse([]byte(`{"node":{"contentOffsetSeconds":"soon"}}`)); err == nil {
		t.Error("a message of another form was accepted")
	}
}

func TestOffset(t *testing.T) {
	t.Parallel()

	for line, want := range map[string]time.Duration{
		`{"replayChatItemAction":{"actions":[],"videoOffsetTimeMsec":"61500"}}`: 61500 * time.Millisecond,
		`{"replayChatItemAction":{"actions":[],"videoOffsetTimeMsec":"-5000"}}`: -5 * time.Second,
		`{"cursor":"c","node":{"contentOffsetSeconds":565}}`:                    565 * time.Second,
		`{"node":{"contentOffsetSeconds":0}}`:                                   0,
	} {
		if got, ok := Offset([]byte(line)); !ok || got != want {
			t.Errorf("%s: %s, %t", line, got, ok)
		}
	}
	for _, line := range []string{``, `nonsense`, `{}`, `[]`, `{"clickTrackingParams":"x"}`, `{"node":null}`, `{"node":{}}`,
		`{"replayChatItemAction":{"videoOffsetTimeMsec":"soon"}}`, `{"replayChatItemAction":{"videoOffsetTimeMsec":7}}`,
		`{"node":{"contentOffsetSeconds":565}`} {
		if got, ok := Offset([]byte(line)); ok {
			t.Errorf("%s: %s", line, got)
		}
	}
}

// emotePictures answers the requests for emotes and notes them.
type emotePictures struct {
	asked []string
	mime  string
	size  int
	err   error
}

func (f *emotePictures) Fetch(_ context.Context, url string) ([]byte, string, error) {
	f.asked = append(f.asked, url)
	data := []byte("picture at " + url)
	if f.size > 0 {
		data = make([]byte, f.size)
	}
	return data, f.mime, f.err
}

func TestTwitchPageShowsEmotes(t *testing.T) {
	t.Parallel()

	raw := writeChat(t,
		twitchLine(t, "a", "A", 1, piece{"Kappa", "25"}, piece{" and ", ""}, piece{"exampleHype", "emotesv2_0123456789abcdef"}),
		twitchLine(t, "b", "B", 2, piece{"exampleHype", "emotesv2_0123456789abcdef"}),
		twitchLine(t, "c", "C", 3, piece{`"><b>`, "../../evil"}))
	pictures := &emotePictures{mime: "image/png"}
	page, result := renderChat(t, Processor{AvatarFetcher: pictures}, raw, domain.ChatMessagesAndAvatars)
	// The most used one first, and nothing for an ID that is none.
	const address = "https://static-cdn.jtvnw.net/emoticons/v2/"
	if want := []string{address + "emotesv2_0123456789abcdef/static/dark/1.0", address + "25/static/dark/1.0"}; !slices.Equal(pictures.asked, want) {
		t.Fatalf("asked for %q", pictures.asked)
	}
	for _, url := range pictures.asked {
		if n := strings.Count(page, base64.StdEncoding.EncodeToString([]byte("picture at "+url))); n != 1 {
			t.Errorf("%s is embedded %d times", url, n)
		}
	}
	const hype = `<span class="emote e0" role="img" title="exampleHype" aria-label="exampleHype"></span>`
	if want := `<div class="text"><span class="emote e1" role="img" title="Kappa" aria-label="Kappa"></span> and ` + hype + `</div>`; !strings.Contains(page, want) {
		t.Errorf("page lacks %s", want)
	}
	if strings.Count(page, hype) != 2 || !strings.Contains(page, `<div class="text">&#34;&gt;&lt;b&gt;</div>`) || strings.Contains(page, "ZgotmplZ") {
		t.Errorf("page = %s", page[strings.Index(page, "<ol>"):])
	}
	if !strings.Contains(page, `content="default-src 'none'; img-src data:; style-src 'unsafe-inline'"`) {
		t.Error("page may load from the network")
	}
	if result.Emotes != 2 || result.Avatars != 0 || len(result.Files) != 2 || result.Files[1].Name != "v.chat_emotes.zip" || len(result.Warnings) != 0 {
		t.Fatalf("result = %+v", result)
	}
	if names := namesInZip(t, result.Files[1]); !slices.Equal(names, []string{"emote-emotesv2_0123456789abcdef.png", "emote-25.png"}) {
		t.Errorf("archive = %q", names)
	}
}

// namesInZip lists the files in an archive, whose size must be the reported one.
func namesInZip(t *testing.T, file domain.File) []string {
	t.Helper()
	if info, err := os.Stat(file.Path); err != nil || info.Size() != file.Size {
		t.Errorf("size of %s: %v, %v", file.Name, info, err)
	}
	archive, err := zip.OpenReader(file.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = archive.Close() }()
	var names []string
	for _, entry := range archive.File {
		names = append(names, entry.Name)
	}
	return names
}

// A page can be made from the file alone, also long after it was fetched.
func TestTwitchPageWithoutAnyRequest(t *testing.T) {
	t.Parallel()

	raw := writeChat(t, twitchLine(t, "a", "A", 3723, piece{"well ", ""}, piece{"Kappa", "25"}))
	pictures := &emotePictures{mime: "image/png"}
	page, result := renderChat(t, Processor{AvatarFetcher: pictures}, raw, domain.ChatMessages)
	if len(pictures.asked) != 0 || len(result.Files) != 1 || result.Emotes != 0 {
		t.Errorf("asked for %q, result %+v", pictures.asked, result)
	}
	for _, want := range []string{"<time>1:02:03</time>", "<strong>A</strong>", "[moderator] [subscriber 12] ", `<div class="text">well Kappa</div>`} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

func TestTwitchPageEscapesHostileChat(t *testing.T) {
	t.Parallel()

	var lines []string
	for i, text := range []string{`<script>alert(1)</script>`, `" onmouseover="alert(1)`, `'><img src=x onerror=alert(1)>`, `</style><script>alert(1)</script>`, "{{.Title}}"} {
		lines = append(lines, twitchLine(t, text, text+"!", i, piece{text, ""}, piece{text, "25"}))
	}
	page, _ := renderChat(t, Processor{AvatarFetcher: &emotePictures{mime: `image/png;x=</style><script>`}}, writeChat(t, lines...), domain.ChatMessagesAndAvatars)
	for _, bad := range []string{"<script", "<img", `" onmouseover="`, "</style><"} {
		if n := strings.Count(page, bad); n > strings.Count("</style></head>", bad) {
			t.Errorf("page holds %q", bad)
		}
	}
	if !strings.Contains(page, `title="&#34; onmouseover=&#34;alert(1)"`) {
		t.Error("the name of an emote is not escaped")
	}
}

func TestEmoteLimitsAndFailures(t *testing.T) {
	t.Parallel()

	var lines []string
	for i := range 30 {
		for range 30 - i {
			lines = append(lines, twitchLine(t, "a", "A", i, piece{fmt.Sprint("emote", i), fmt.Sprint(i)}))
		}
	}
	raw := writeChat(t, lines...)
	for name, test := range map[string]struct {
		pictures *emotePictures
		change   func(*Processor)
		emotes   int
		warnings int
	}{
		"count":           {&emotePictures{mime: "image/png"}, func(p *Processor) { p.MaxEmotes = 10 }, 10, 1},
		"size":            {&emotePictures{mime: "image/png", size: 1000}, func(p *Processor) { p.MaxEmoteTotal = 4_500 }, 4, 26},
		"too large a one": {&emotePictures{mime: "image/png", size: 1000}, func(p *Processor) { p.MaxAvatarFile = 999 }, 0, 30},
		"refused":         {&emotePictures{mime: "image/png", err: errors.New("HTTP status 403")}, nil, 0, 30},
		"no picture":      {&emotePictures{mime: "text/html"}, nil, 0, 30},
		"no fetcher":      {nil, func(p *Processor) { p.AvatarFetcher = nil }, 0, 1},
		"all":             {&emotePictures{mime: "image/png"}, nil, 30, 0},
	} {
		p := Processor{AvatarFetcher: test.pictures}
		if test.change != nil {
			test.change(&p)
		}
		page, result := renderChat(t, p, raw, domain.ChatMessagesAndAvatars)
		if result.Emotes != test.emotes || len(result.Warnings) != test.warnings || len(result.Files) != 1+min(test.emotes, 1) {
			t.Errorf("%s: %d emotes, %d warnings, %d files", name, result.Emotes, len(result.Warnings), len(result.Files))
		}
		// The most used ones have pictures, and the others stay readable.
		if got := strings.Contains(page, `title="emote0"`); got != (test.emotes > 0) {
			t.Errorf("%s: picture of the most used emote: %t", name, got)
		}
		if got := strings.Contains(page, `<div class="text">emote29</div>`); got != (test.emotes < 30) {
			t.Errorf("%s: the least used emote as text: %t", name, got)
		}
	}
}

// Nothing of this may change the pages of YouTube.
func TestOtherPagesHaveNoEmotes(t *testing.T) {
	t.Parallel()

	page, result := renderChat(t, Processor{AvatarFetcher: avatarByURL{"image/png"}},
		writeChat(t, chatText(t, "A", "UCa", "hello", "https://chat.example/a")), domain.ChatMessagesAndAvatars)
	if strings.Contains(page, "emote") || result.Avatars != 1 || result.Emotes != 0 || result.Files[1].Name != "v.chat_avatars.zip" {
		t.Errorf("result = %+v, page = %s", result, page)
	}
}

func TestLongTwitchChatCutOffAtTheEnd(t *testing.T) {
	t.Parallel()

	whole := twitchLine(t, "a", "A", 1, piece{"kept", ""})
	page, result := renderChat(t, Processor{}, writeChat(t, whole, whole[:len(whole)/2]), domain.ChatMessages)
	if !strings.Contains(page, "kept") || len(result.Warnings) != 1 {
		t.Errorf("warnings = %v", result.Warnings)
	}
}
