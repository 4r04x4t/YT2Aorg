package livechat

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// replayLine is one text message as YouTube's chat replay has it. clock is the
// time that YouTube shows next to it.
func replayLine(t testing.TB, offset, clock string, runs ...map[string]any) string {
	t.Helper()
	renderer := map[string]any{
		"message": map[string]any{"runs": runs}, "authorName": map[string]any{"simpleText": "@viewer"},
		"timestampUsec": "1726651445893842",
	}
	if clock != "" {
		renderer["timestampText"] = map[string]any{"simpleText": clock}
	}
	line, err := json.Marshal(map[string]any{"replayChatItemAction": map[string]any{
		"videoOffsetTimeMsec": offset,
		"actions": []any{map[string]any{"addChatItemAction": map[string]any{
			"item": map[string]any{"liveChatTextMessageRenderer": renderer},
		}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return string(line)
}

func text(text string) map[string]any { return map[string]any{"text": text} }

func emoji(id string, custom bool, shortcuts ...string) map[string]any {
	fields := map[string]any{"emojiId": id, "shortcuts": shortcuts}
	if custom {
		fields["isCustomEmoji"] = true
	}
	return map[string]any{"emoji": fields}
}

var (
	shownText = regexp.MustCompile(`<div class="text">([^<]*)</div>`)
	shownTime = regexp.MustCompile(`<time>([^<]*)</time>`)
)

func shown(page string, what *regexp.Regexp) []string {
	var found []string
	for _, match := range what.FindAllStringSubmatch(page, -1) {
		found = append(found, match[1])
	}
	return found
}

func TestChatPageShowsEmojisAsCharacters(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		runs []map[string]any
		want string
	}{
		{"character", []map[string]any{text("cool "), emoji("😎", false, ":smiling_face_with_sunglasses:", "B)")}, "cool 😎"},
		{"several characters in one", []map[string]any{emoji("👩‍👩‍👧", false, ":family:"), emoji("🇭🇺", false, ":flag:")}, "👩‍👩‍👧🇭🇺"},
		{"key with a digit", []map[string]any{emoji("1️⃣", false, ":keycap_1:")}, "1️⃣"},
		{"emoji of a channel", []map[string]any{emoji("UCkszU2WH9gy1mb0dV-11UJg/ssIfY7OFG5OykQOpn4CQCw", true, ":chillwcat:", ":other:")}, ":chillwcat:"},
		{"emoji of a channel, not marked as such", []map[string]any{emoji("UCkszU2WH9gy1mb0dV-11UJg/ssIfY7OFG5OykQOpn4CQCw", false, ":chillwcat:")}, ":chillwcat:"},
		{"emoji of a channel with a foreign name", []map[string]any{emoji("árvíz", true, ":árvíz:")}, ":árvíz:"},
		{"no name", []map[string]any{emoji("wave", false)}, "wave"},
		{"markup", []map[string]any{emoji("<b>é</b>", false, ":b:")}, "&lt;b&gt;é&lt;/b&gt;"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			page, _ := renderChat(t, Processor{}, writeChat(t, replayLine(t, "1000", "0:01", tc.runs...)), domain.ChatMessages)
			if got := shown(page, shownText); len(got) != 1 || got[0] != tc.want {
				t.Errorf("page shows %q, want %q", got, tc.want)
			}
		})
	}
}

// YouTube gives messages from before the start the position 0 in the video. Only
// the text of the time tells when they were written.
func TestChatPageMarksMessagesFromBeforeTheStart(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ offset, clock, want string }{
		{"0", "-0:31", "-0:00:31"},
		{"0", "-12:03", "-0:12:03"},
		{"0", "-1:02:03", "-1:02:03"},
		{"0", "\u22120:31", "-0:00:31"},
		{"0", "0:00", "0:00:00"},
		{"0", "0:05", "0:00:00"},
		{"0", "", "0:00:00"},
		{"44937", "0:44", "0:00:44"},
		{"44937", "-0:44", "0:00:44"}, // the position in the video is more exact
		{"0", "-", "0:00:00"},
		{"0", "-soon", "0:00:00"},
		{"0", "-1:2:3:4", "0:00:00"},
		{"0", "-1:-2", "0:00:00"},
		{"0", "-99999999999999999999:00", "0:00:00"},
		{"0", "-9999999999:00", "0:00:00"},
		{"0", "-4000000:00:00", "0:00:00"}, // more than a duration can hold
	} {
		page, _ := renderChat(t, Processor{}, writeChat(t, replayLine(t, tc.offset, tc.clock, text("hi"))), domain.ChatMessages)
		if got := shown(page, shownTime); len(got) != 1 || got[0] != tc.want {
			t.Errorf("offset %s with %q is shown as %q, want %q", tc.offset, tc.clock, got, tc.want)
		}
		if !strings.Contains(page, "a minus sign marks a message from before the start") {
			t.Error("the page does not explain the minus sign")
		}
	}
}

func TestChatPageHasTheTitleOfTheVideo(t *testing.T) {
	t.Parallel()

	raw := writeChat(t, replayLine(t, "1000", "0:01", text("hi")))
	page, result := renderChat(t, Processor{Title: `Élő <script>alert("1")</script>`}, raw, domain.ChatMessages)
	const want = `Élő &lt;script&gt;alert(&#34;1&#34;)&lt;/script&gt; — live chat`
	for _, element := range []string{"<title>" + want + "</title>", "<h1>" + want + "</h1>"} {
		if !strings.Contains(page, element) {
			t.Errorf("page lacks %s:\n%s", element, page)
		}
	}
	if !strings.Contains(page, "Video v.") {
		t.Error("the page does not say which video it belongs to")
	}
	if result.Files[0].Name != "v.live_chat.html" {
		t.Errorf("the title changed the file name to %s", result.Files[0].Name)
	}
	// Without a title the ID has to do.
	page, _ = renderChat(t, Processor{}, raw, domain.ChatMessages)
	if !strings.Contains(page, "<title>v — live chat</title>") {
		t.Errorf("page without a title:\n%s", page)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(chatFixture))
	f.Add([]byte(replayLine(f, "0", "-1:02:03", emoji("😎", false, ":cool:"), text("x"))))
	f.Fuzz(func(t *testing.T, line []byte) {
		messages, err := Parse(line)
		if err != nil {
			return
		}
		for _, message := range messages {
			shown := avatarSet{}.view(message).Offset
			if !regexp.MustCompile(`^-?\d+:[0-5]\d:[0-5]\d$`).MatchString(shown) {
				t.Errorf("time is shown as %q", shown)
			}
		}
		if again, err := Parse(line); err != nil || !slices.EqualFunc(messages, again, func(a, b Message) bool { return a.Text == b.Text }) {
			t.Errorf("a second look gives %v, %v", again, err)
		}
	})
}
