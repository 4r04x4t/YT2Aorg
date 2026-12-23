package livechat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// chatText is one text message in yt-dlp's format.
func chatText(t testing.TB, author, channel, text, avatar string) string {
	t.Helper()
	renderer := map[string]any{
		"message":                 map[string]any{"runs": []any{map[string]any{"text": text}}},
		"authorName":              map[string]any{"simpleText": author},
		"authorExternalChannelId": channel,
		"authorBadges": []any{map[string]any{
			"liveChatAuthorBadgeRenderer": map[string]any{"tooltip": text},
		}},
	}
	if avatar != "" {
		renderer["authorPhoto"] = map[string]any{"thumbnails": []any{map[string]any{"url": avatar}}}
	}
	line, err := json.Marshal(map[string]any{
		"replayChatItemAction": map[string]any{"actions": []any{map[string]any{
			"addChatItemAction": map[string]any{"item": map[string]any{"liveChatTextMessageRenderer": renderer}},
		}}},
		"videoOffsetTimeMsec": "1000",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(line)
}

func writeChat(t testing.TB, lines ...string) domain.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "v.live_chat.json")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return domain.File{Name: filepath.Base(path), Path: path}
}

func renderChat(t testing.TB, p Processor, raw domain.File, mode domain.ChatMode) (string, Result) {
	t.Helper()
	result, err := p.Process(t.Context(), raw, "v", mode)
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(result.Files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(page)) != result.Files[0].Size {
		t.Fatalf("reported size %d, page has %d bytes", result.Files[0].Size, len(page))
	}
	return string(page), result
}

// avatarByURL answers with the URL itself as image data.
type avatarByURL struct{ mime string }

func (f avatarByURL) Fetch(_ context.Context, url string) ([]byte, string, error) {
	return []byte("image of " + url), f.mime, nil
}

func TestChatPageHoldsEachAvatarOnce(t *testing.T) {
	t.Parallel()

	var lines []string
	for i := range 200 {
		author := fmt.Sprintf("author%d", i%2)
		lines = append(lines, chatText(t, author, "UC"+author, "hello", "https://chat.example/"+author))
	}
	lines = append(lines, chatText(t, "plain", "UCplain", "no picture", ""))
	page, result := renderChat(t, Processor{AvatarFetcher: avatarByURL{"image/png"}},
		writeChat(t, lines...), domain.ChatMessagesAndAvatars)

	for _, author := range []string{"author0", "author1"} {
		data := base64.StdEncoding.EncodeToString([]byte("image of https://chat.example/" + author))
		if got := strings.Count(page, data); got != 1 {
			t.Errorf("picture of %s is embedded %d times, want once", author, got)
		}
	}
	for class, want := range map[string]int{"a0": 100, "a1": 100} {
		if got := strings.Count(page, `<span class="avatar `+class+`"></span>`); got != want {
			t.Errorf("class %s is used %d times, want %d", class, got, want)
		}
		if !strings.Contains(page, "."+class+"{background-image:url(data:image/png;base64,") {
			t.Errorf("page has no picture for class %s", class)
		}
	}
	if got := strings.Count(page, "<span></span>"); got != 1 {
		t.Errorf("%d messages without a picture, want 1", got)
	}
	if strings.Contains(page, "ZgotmplZ") {
		t.Error("html/template rejected a value")
	}
	if len(result.Files) != 2 {
		t.Errorf("files = %+v, want page and pictures", result.Files)
	}
}

func TestChatPageEscapesHostileChat(t *testing.T) {
	t.Parallel()

	hostile := []string{
		`<script>alert(1)</script>`,
		`"><img src=x onerror=alert(1)>`,
		`' onmouseover='alert(1)`,
		`</style><script>alert(1)</script>`,
		`</ol></body><iframe src="https://evil.example"></iframe>`,
		`a0}body{background:url(https://evil.example)}`,
		"{{.Title}}",
		"\u202e\x00<svg/onload=alert(1)>",
	}
	var lines []string
	for _, text := range hostile {
		lines = append(lines, chatText(t, text, text, text, "https://evil.example/"+text))
	}
	// The picture server is not trusted either: its content type becomes part
	// of the page.
	page, _ := renderChat(t, Processor{
		AvatarFetcher: avatarByURL{`image/png;x=);}</style><script>alert(1)</script>`},
	}, writeChat(t, lines...), domain.ChatMessagesAndAvatars)

	tag := regexp.MustCompile(`<[a-zA-Z/!][^>]*>`)
	allowed := regexp.MustCompile(`^</?(!doctype html|html( lang="en")?|head|meta [^>]*|title|style|body|header|h1|p|ol|li|time|span( class="(avatar a\d+|badges)")?|div( class="text")?|strong|small)>$`)
	for _, found := range tag.FindAllString(page, -1) {
		if !allowed.MatchString(found) {
			t.Errorf("page holds unexpected markup %q", found)
		}
	}
	style, _, _ := strings.Cut(page, "</style>")
	if strings.Contains(style, "evil.example") {
		t.Error("chat text reached the style sheet")
	}
	if !strings.Contains(page, `content="default-src 'none'; img-src data:; style-src 'unsafe-inline'"`) {
		t.Error("page may load from the network")
	}
	if !strings.Contains(page, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("hostile text is not shown as text")
	}
}

func TestChatTimes(t *testing.T) {
	t.Parallel()

	start := time.Unix(1_700_000_000, 0)
	sent := func(offset time.Duration) string {
		return fmt.Sprintf(`"timestampUsec":"%d"`, start.Add(offset).UnixMicro())
	}
	line := func(replayOffset, top, timestamp string) string {
		return `{"replayChatItemAction":{` + replayOffset + `"actions":[{"addChatItemAction":{"item":{` +
			`"liveChatTextMessageRenderer":{"authorName":{"simpleText":"A"},` + timestamp + `}}}}]}` + top + `}`
	}
	const live = `,"videoOffsetTimeMsec":"5000","isLive":true`
	for _, tc := range []struct {
		name  string
		line  string
		start time.Time
		want  string
	}{
		{name: "replay keeps the time inside the action", want: "1:02:03",
			line: line(`"videoOffsetTimeMsec":"3723000",`, "", sent(time.Hour))},
		{name: "live chat counts from the stream start", start: start, want: "2:00:00",
			line: line("", live, sent(2*time.Hour))},
		{name: "message before the start", start: start, want: "-0:01:30",
			line: line("", live, sent(-90*time.Second))},
		{name: "unknown start", want: "0:00:05", line: line("", live, sent(2*time.Hour))},
		{name: "message without its own time", start: start, want: "0:00:05",
			line: line("", live, `"timestampUsec":""`)},
		{name: "replay ignores the start", start: start, want: "0:00:07",
			line: line(`"videoOffsetTimeMsec":"7000",`, "", sent(time.Hour))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			page, _ := renderChat(t, Processor{StreamStart: tc.start}, writeChat(t, tc.line), domain.ChatMessages)
			if !strings.Contains(page, "<time>"+tc.want+"</time>") {
				t.Fatalf("page lacks time %s: %s", tc.want, page[strings.Index(page, "<ol>"):])
			}
		})
	}
}

func TestChatCutOffAtTheEndKeepsTheReplay(t *testing.T) {
	t.Parallel()

	whole := chatText(t, "A", "UCa", "kept", "")
	page, result := renderChat(t, Processor{}, writeChat(t, whole, whole[:len(whole)/2]), domain.ChatMessages)
	if !strings.Contains(page, "kept") || len(result.Warnings) != 1 {
		t.Fatalf("warnings = %v, page keeps the message: %t", result.Warnings, strings.Contains(page, "kept"))
	}

	// Damage in the middle is not a cut-off end and must not go unnoticed.
	raw := writeChat(t, whole, whole[:len(whole)/2], whole)
	if _, err := (Processor{}).Process(t.Context(), raw, "v", domain.ChatMessages); err == nil {
		t.Fatal("chat with an unreadable line in the middle was accepted")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(raw.Path), "v.live_chat.html")); !os.IsNotExist(err) {
		t.Fatalf("a page was left behind: %v", err)
	}
}

func TestChatPageSizeDoesNotGrowWithAvatars(t *testing.T) {
	const messages = 5_000
	line := chatText(t, "A", "UCa", strings.Repeat("x", 500), "https://chat.example/a")
	lines := make([]string, messages)
	for i := range lines {
		lines[i] = line
	}
	raw := writeChat(t, lines...)
	picture := strings.Repeat("p", 4_000)
	page, _ := renderChat(t, Processor{AvatarFetcher: &fakeAvatarFetcher{data: []byte(picture), mime: "image/png"}},
		raw, domain.ChatMessagesAndAvatars)
	if limit := messages * 1_500; len(page) > limit {
		t.Fatalf("page has %d bytes for %d messages, want at most %d", len(page), messages, limit)
	}
}
