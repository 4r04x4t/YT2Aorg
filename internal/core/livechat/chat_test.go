package livechat

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const chatFixture = `{"replayChatItemAction":{"actions":[{"addChatItemAction":{"item":{"liveChatTextMessageRenderer":{"message":{"runs":[{"text":"<script>boom()</script>"},{"emoji":{"shortcuts":[":wave:"]}}]},"authorName":{"simpleText":"Evil <b>"},"authorPhoto":{"thumbnails":[{"url":"https://chat.example/avatar.png"}]},"authorExternalChannelId":"UCinvented","authorBadges":[{"liveChatAuthorBadgeRenderer":{"tooltip":"Member","icon":{"iconType":"MEMBER"}}}],"timestampUsec":"1733832000000000"}}}}]},"videoOffsetTimeMsec":"1234"}`

type fakeAvatarFetcher struct {
	calls int
	data  []byte
	mime  string
	err   error
}

func (f *fakeAvatarFetcher) Fetch(context.Context, string) ([]byte, string, error) {
	f.calls++
	return append([]byte(nil), f.data...), f.mime, f.err
}

func TestParsePublicChatKeepsVisibleFields(t *testing.T) {
	t.Parallel()

	messages, err := Parse([]byte(chatFixture + "\n" + chatFixture + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("messages = %+v", messages)
	}
	first := messages[0]
	if first.Author != "Evil <b>" || first.ChannelID != "UCinvented" ||
		first.Text != "<script>boom()</script>:wave:" ||
		len(first.Badges) != 1 || first.Badges[0] != "Member" ||
		first.Offset != 1234*1e6 || first.AvatarURL != "https://chat.example/avatar.png" {
		t.Fatalf("message = %+v", first)
	}
}

func TestParseRejectsMalformedInputAndBounds(t *testing.T) {
	t.Parallel()

	for _, raw := range [][]byte{
		[]byte(`{"broken":`),
		[]byte(strings.Repeat("x", maxScanLine+1)),
	} {
		if _, err := Parse(raw); err == nil {
			t.Fatal("malformed chat accepted")
		}
	}
}

func TestParseRendererVariantsAndOptionalFields(t *testing.T) {
	t.Parallel()

	raw := `{"replayChatItemAction":{"actions":[{"addChatItemAction":{"item":{"liveChatMembershipItemRenderer":{"headerSubtext":{"runs":[{"text":"joined"}]},"authorName":{"simpleText":"Member"},"timestampUsec":"1"}}}}]}}`
	messages, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].Text != "joined" ||
		messages[0].ChannelURL != "" || messages[0].AvatarURL != "" ||
		len(messages[0].Badges) != 0 {
		t.Fatalf("messages = %+v", messages)
	}
	withoutOffset := `{"replayChatItemAction":{"actions":[]},` +
		`"videoOffsetTimeMsec":"not-a-number"}`
	if _, err := Parse([]byte(withoutOffset)); err == nil {
		t.Fatal("invalid offset accepted")
	}
	ignored := `{"replayChatItemAction":{"actions":[{"notChat":{}}]}}`
	if messages, err := Parse([]byte(ignored)); err != nil || len(messages) != 0 {
		t.Fatalf("ignored renderer = %+v %v", messages, err)
	}
}

func TestParseEmojiAndBadgeFallbacks(t *testing.T) {
	t.Parallel()

	raw := strings.Replace(chatFixture,
		`{"text":"<script>boom()</script>"},{"emoji":{"shortcuts":[":wave:"]}}`,
		`{"emoji":{"emojiId":"wave"}}`, 1)
	raw = strings.Replace(raw,
		`"tooltip":"Member","icon":{"iconType":"MEMBER"}`,
		`"icon":{"iconType":"MODERATOR"}`, 1)
	messages, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].Text != "wave" ||
		len(messages[0].Badges) != 1 || messages[0].Badges[0] != "MODERATOR" {
		t.Fatalf("messages = %+v", messages)
	}
}

func TestProcessorBuildsEscapedOfflineViewerAndSafeZip(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	rawPath := filepath.Join(dir, "live.live_chat.json")
	if err := os.WriteFile(rawPath, []byte(chatFixture+"\n"+chatFixture+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fetcher := &fakeAvatarFetcher{data: []byte{0x89, 'P', 'N', 'G'}, mime: "image/png"}
	processor := Processor{
		AvatarFetcher:  fetcher,
		MaxAvatars:     4,
		MaxAvatarFile:  1024,
		MaxAvatarTotal: 2048,
	}
	result, err := processor.Process(t.Context(), domain.File{
		Name: filepath.Base(rawPath), Path: rawPath,
	}, "live-item", domain.ChatMessagesAndAvatars)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 2 || fetcher.calls != 1 || len(result.Warnings) != 0 {
		t.Fatalf("result=%+v calls=%d warnings=%v", result, fetcher.calls, result.Warnings)
	}
	html, err := os.ReadFile(result.Files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	requireSafeChatPage(t, string(html))
	reader, err := zip.OpenReader(result.Files[1].Path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	if len(reader.File) != 1 {
		t.Fatalf("zip files = %d", len(reader.File))
	}
	requireSafeZipName(t, reader.File[0].Name)
}

func TestProcessorHonorsLimitsAndMessageOnlyMode(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	rawPath := filepath.Join(dir, "live.live_chat.json")
	if err := os.WriteFile(rawPath, []byte(chatFixture+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fetcher := &fakeAvatarFetcher{err: errors.New("timeout"), data: []byte("ignored"), mime: "image/png"}
	processor := Processor{AvatarFetcher: fetcher, MaxAvatars: 1, MaxAvatarFile: 2, MaxAvatarTotal: 2}
	result, err := processor.Process(t.Context(), domain.File{
		Name: filepath.Base(rawPath), Path: rawPath,
	}, "live-item", domain.ChatMessagesAndAvatars)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Warnings) != 1 || len(result.Files) != 1 {
		t.Fatalf("fallback result = %+v", result)
	}
	messagesOnly := Processor{AvatarFetcher: fetcher}
	result, err = messagesOnly.Process(t.Context(), domain.File{
		Name: filepath.Base(rawPath), Path: rawPath,
	}, "live-item", domain.ChatMessages)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 1 || fetcher.calls != 1 {
		t.Fatalf("message-only files=%d calls=%d", len(result.Files), fetcher.calls)
	}
	off, err := messagesOnly.Process(t.Context(), domain.File{
		Name: filepath.Base(rawPath), Path: rawPath,
	}, "live-item", domain.ChatOff)
	if err != nil || len(off.Files) != 0 {
		t.Fatalf("off result = %+v %v", off, err)
	}
}

func TestAvatarPolicies(t *testing.T) {
	t.Parallel()

	messages := []Message{
		{Author: "A", ChannelID: "A", AvatarURL: "https://chat.example/a.png"},
		{Author: "B", ChannelID: "B", AvatarURL: "https://chat.example/b.png"},
	}
	fetcher := &fakeAvatarFetcher{data: []byte("1234"), mime: "image/gif"}
	processor := Processor{
		AvatarFetcher: fetcher, MaxAvatars: 1, MaxAvatarFile: 3,
		MaxAvatarTotal: 3,
	}
	avatars, _, warnings := processor.fetchAvatars(t.Context(), messages)
	if len(avatars) != 0 || len(warnings) == 0 {
		t.Fatalf("limited avatars=%d warnings=%v", len(avatars), warnings)
	}
	processor.MaxAvatarFile, processor.MaxAvatarTotal = 10, 10
	processor.AvatarFetcher = &fakeAvatarFetcher{data: []byte("ok"), mime: "text/plain"}
	_, _, warnings = processor.fetchAvatars(t.Context(), messages[:1])
	if len(warnings) == 0 {
		t.Fatal("unsupported avatar accepted")
	}
	processor.AvatarFetcher = nil
	_, _, warnings = processor.fetchAvatars(t.Context(), messages[:1])
	if len(warnings) == 0 {
		t.Fatal("missing avatar fetcher ignored")
	}
	processor = Processor{
		AvatarFetcher: &fakeAvatarFetcher{data: []byte("ok"), mime: "image/png"},
		MaxAvatars:    1, MaxAvatarFile: 10, MaxAvatarTotal: 10,
	}
	avatars, _, warnings = processor.fetchAvatars(t.Context(), messages)
	if len(avatars) != 1 || len(warnings) == 0 {
		t.Fatalf("count-limited avatars=%d warnings=%v", len(avatars), warnings)
	}
	noURL, noTypes, noWarnings := processor.fetchAvatars(t.Context(), []Message{{Author: "A"}})
	if len(noURL) != 0 || len(noTypes) != 0 || len(noWarnings) != 0 {
		t.Fatalf("no avatar URL = %v %v %v", noURL, noTypes, noWarnings)
	}
}

func TestChatHelperAndOutputErrors(t *testing.T) {
	t.Parallel()

	for mime, want := range map[string]string{
		"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp",
		"image/gif": "gif", "text/plain": "",
	} {
		extension, ok := imageMIME(mime)
		if extension != want || ok != (want != "") {
			t.Errorf("imageMIME(%q) = %q %t", mime, extension, ok)
		}
	}
	if formatOffset(3661*time.Second) != "1:01:01" {
		t.Fatal("offset formatting")
	}
	if safeStem("../../") == ".." || strings.Contains(safeStem("../../"), "/") {
		t.Fatal("unsafe stem")
	}
	view := makeView([]Message{{Author: "No channel", AvatarURL: "https://chat.example/a"}})
	applyAvatars(view, map[string][]byte{"No channel": {'x'}}, map[string]string{"No channel": "image/png"})
	if view[0].Avatar == "" {
		t.Fatal("author fallback avatar was not applied")
	}
	missing := filepath.Join(t.TempDir(), "missing", "page.html")
	if err := writeHTML(missing, "title", nil); err == nil {
		t.Fatal("HTML write into missing directory succeeded")
	}
	if err := writeAvatarZip(missing, map[string][]byte{"a": []byte("x")}, map[string]string{"a": "image/png"}); err == nil {
		t.Fatal("zip write into missing directory succeeded")
	}
}

func TestProcessorReportsFileAndTemplateErrors(t *testing.T) {
	t.Parallel()

	processor := Processor{}
	if _, err := processor.Process(t.Context(), domain.File{
		Name: "missing", Path: filepath.Join(t.TempDir(), "missing"),
	}, "item", domain.ChatMessages); err == nil {
		t.Fatal("missing raw chat accepted")
	}

	dir := t.TempDir()
	raw := filepath.Join(dir, "chat.json")
	if err := os.WriteFile(raw, []byte(chatFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(dir, "item.live_chat.html")
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := processor.Process(t.Context(), domain.File{
		Name: filepath.Base(raw), Path: raw,
	}, "item", domain.ChatMessages); err == nil {
		t.Fatal("HTML output collision accepted")
	}
}

var _ ports.ChatAvatarFetcher = (*fakeAvatarFetcher)(nil)

func requireSafeChatPage(t *testing.T, page string) {
	t.Helper()
	for _, safe := range []string{"&lt;script&gt;boom()&lt;/script&gt;", "Evil &lt;b&gt;", "data:image/png;base64,"} {
		if !strings.Contains(page, safe) {
			t.Errorf("page lacks %q", safe)
		}
	}
	if strings.Contains(page, `<script>boom`) || strings.Contains(page, `src="https://`) {
		t.Fatalf("page contains unsafe executable or external asset: %s", page)
	}
}

func requireSafeZipName(t *testing.T, name string) {
	t.Helper()
	if filepath.IsAbs(name) || strings.Contains(name, "..") || strings.Contains(name, "/") {
		t.Fatalf("unsafe zip name %q", name)
	}
}
