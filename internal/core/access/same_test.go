package access

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// media returns the metadata of a video of which the site tells neither for whom
// it is nor how long it is. selected is what yt-dlp would download.
func media(selected string) domain.Info {
	silent := info("", 0)
	silent.Raw = json.RawMessage(selected)
	return silent
}

const (
	whole   = `{"url":"https://cdn.example/media/whole.mp4?token=a","format_id":"0"}`
	trailer = `{"url":"https://cdn.example/media/trailer.mp4?token=b","format_id":"0"}`
)

func TestCompareWithoutALength(t *testing.T) {
	long := media(whole)
	long.Duration = 3600
	streaming := media(`{"url":"https://cdn.example/v1/playlist/AAA.m3u8","format_id":"1080p"}`)
	streaming.IsLive = true
	other := media(`{"url":"https://cdn.example/v1/playlist/BBB.m3u8","format_id":"720p"}`)
	other.LiveStatus = "is_live"
	page := media(whole)
	page.IsLive, page.Extractor = true, "generic"
	pageForVisitors := media(trailer)
	pageForVisitors.IsLive, pageForVisitors.Extractor = true, "generic"
	renamed := media(whole)
	renamed.ID = "another"
	for _, tt := range []struct {
		name           string
		login, visitor domain.Info
		want           likeness
	}{
		{"the same address, another token", media(whole), media(strings.Replace(whole, "token=a", "token=z", 1)), same},
		{"a trailer", media(whole), media(trailer), different},
		{"only the login is told a length", long, media(trailer), different},
		{"only the login is told a length, the same address", long, media(whole), same},
		{"another ID", media(whole), renamed, different},
		{"picture and sound", media(`{"requested_formats":[{"url":"https://a.example/v","format_id":"1"},{"url":"https://a.example/a","format_id":"2"}]}`),
			media(`{"requested_formats":[{"url":"https://a.example/v","format_id":"1"},{"url":"https://a.example/a","format_id":"2"}]}`), same},
		{"visitors get no sound", media(`{"requested_formats":[{"url":"https://a.example/v","format_id":"1"},{"url":"https://a.example/a","format_id":"2"}]}`),
			media(`{"url":"https://a.example/v","format_id":"1"}`), different},
		{"another size at the same address", media(`{"url":"https://a.example/v","filesize":100}`), media(`{"url":"https://a.example/v","filesize":10}`), different},
		{"the same size on another host", media(`{"url":"https://a.example/x1/v","filesize":100}`), media(`{"url":"https://b.example/x2/v","filesize":100}`), same},
		{"an address made for one request", media(`{"url":"https://a.example/signed-1/index.m3u8","format_id":"hls"}`),
			media(`{"url":"https://a.example/signed-2/index.m3u8","format_id":"hls"}`), unknown},
		{"no media named", media(`{}`), media(`{}`), unknown},
		{"no document", info("", 0), info("", 0), unknown},
		{"a running stream has no length", streaming, other, same},
		{"a running stream of an unknown page", page, pageForVisitors, different},
	} {
		if got := likenessOf(tt.login, tt.visitor); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestLookWithoutALength: a page shows visitors a trailer and members the whole
// film, and yt-dlp cannot tell the length of either.
func TestLookWithoutALength(t *testing.T) {
	member := session("member", func(s *domain.Session) { s.Member = true })
	plain := session("plain", nil)
	keep := []domain.MembersRule{{Mode: domain.MembersKeepPrivate}}
	publish := []domain.MembersRule{{Site: site, Channel: channel, Mode: domain.MembersPublish}}
	proof := []domain.Confirmation{confirmed(domain.ConfirmChannel, channel)}
	signed := func(n string) domain.Info {
		return media(`{"url":"https://cdn.example/` + n + `/index.m3u8","format_id":"0"}`)
	}
	short, long := info("", 0), info("", 0)
	short.Duration, long.Duration = 60, 3600
	members := Seen{Audience: "subscriber_only"}
	broken := errors.New("connection reset")
	for _, tt := range []unstatedCase{
		{name: "cookies file, a trailer for the others", file: true, answers: map[string]any{"file": media(whole), "": media(trailer)},
			asked: "file,,", action: Skip, err: domain.ErrMembersOnly, seen: members},
		{name: "cookies file, the same for the others", file: true, answers: map[string]any{"file": media(whole), "": media(whole)},
			asked: "file,,", action: Publish},
		{name: "cookies file, nothing to compare", file: true, answers: map[string]any{"file": signed("a"), "": signed("b")},
			asked: "file,,", action: Skip, err: domain.ErrAccessUnclear},
		{name: "cookies file, a trailer, kept", file: true, rules: keep, answers: map[string]any{"file": media(whole), "": media(trailer)},
			asked: "file,,", action: KeepPrivate, seen: members},

		// The first request has no login, and the site does not refuse it.
		{name: "saved login, a trailer for the others", sessions: []domain.Session{member}, rules: keep,
			answers: map[string]any{"": media(trailer), "member": media(whole)}, asked: ",member,", action: KeepPrivate, seen: members, again: "member"},
		{name: "saved login, a trailer with a length", sessions: []domain.Session{member}, rules: keep,
			answers: map[string]any{"": short, "member": long}, asked: ",member,", action: KeepPrivate, seen: members, again: "member"},
		{name: "saved login, confirmed", sessions: []domain.Session{member}, rules: publish, proofs: proof,
			answers: map[string]any{"": media(trailer), "member": media(whole)}, asked: ",member,", action: Publish, seen: members, again: "member"},
		{name: "saved login, the same for the others", sessions: []domain.Session{member}, rules: keep,
			answers: map[string]any{"": media(whole), "member": media(whole)}, asked: ",member,", action: Publish},
		{name: "saved login, nothing to compare", sessions: []domain.Session{member}, rules: keep,
			answers: map[string]any{"": signed("a"), "member": signed("b")}, asked: ",member,", action: KeepPrivate, again: "member"},
		{name: "saved login, nothing chosen", sessions: []domain.Session{member},
			answers: map[string]any{"": media(trailer)}, asked: ",", action: Publish},
		{name: "a login without the mark", sessions: []domain.Session{plain}, rules: keep,
			answers: map[string]any{"": media(trailer)}, asked: ",", action: Publish},
		{name: "saved login, but the site says who may see it", sessions: []domain.Session{member}, rules: keep,
			answers: map[string]any{"": info("public", 0)}, asked: ",", action: Publish},
		{name: "saved login, refused", sessions: []domain.Session{member}, rules: keep,
			answers: map[string]any{"": media(whole), "member": domain.ErrMembersOnly}, asked: ",member,", action: Publish},
		{name: "saved login, no answer", sessions: []domain.Session{member}, rules: keep,
			answers: map[string]any{"": media(trailer), "member": broken}, asked: ",member,", err: broken, again: "member"},
		{name: "saved login that cannot be opened", sessions: []domain.Session{member}, rules: keep,
			answers: map[string]any{"": media(whole), "member": fmt.Errorf("open: %w", ErrSecretKey)}, asked: ",member,,", action: Publish},
	} {
		t.Run(tt.name, func(t *testing.T) { tt.run(t) })
	}
}
