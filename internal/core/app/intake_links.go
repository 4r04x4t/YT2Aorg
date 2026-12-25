package app

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

const (
	// MaxLinks bounds the links of one message, text or file.
	MaxLinks = 50
	// MaxListedLinks bounds how many refused links are kept with their reason.
	MaxListedLinks = 20
	// maxLinkBytes is longer than any address that a browser or a site accepts.
	maxLinkBytes = 8 << 10
	// maxRefusedBytes bounds what is kept of a refused text, which can be a whole
	// file without a line break.
	maxRefusedBytes = 1 << 10
	// aroundLinks are characters that people put around a link in a text.
	aroundLinks = "<>()[]{}.,!?;:'\"\ufeff"
)

// RefusalCode tells why a link was not accepted. Every interface has its own
// texts for the codes.
type RefusalCode string

// Reasons to refuse a link.
const (
	RefusedUnreadable   RefusalCode = "unreadable"
	RefusedLinksLimit   RefusalCode = "links_limit"
	RefusedEntriesLimit RefusalCode = "entries_limit"
	// RefusedListingTimeout is a channel or list that was not read completely, and
	// RefusedListingBusy one that did not get its turn.
	RefusedListingTimeout RefusalCode = "listing_timeout"
	RefusedListingBusy    RefusalCode = "listing_busy"
	RefusedBotCheck       RefusalCode = "bot_check"
	// RefusedSitePaused is a channel or list of a site that is left alone after a bot
	// check. RefusedLink.Until tells how long.
	RefusedSitePaused  RefusalCode = "site_paused"
	RefusedUnreachable RefusalCode = "unreachable"
	RefusedTimeout     RefusalCode = "timeout"
	RefusedNotAllowed  RefusalCode = "not_allowed"
	RefusedUnsafe      RefusalCode = "unsafe"
	RefusedMembersOnly RefusalCode = "members_only"
	// RefusedSubscribersOnly is RefusedMembersOnly on Twitch.
	RefusedSubscribersOnly RefusalCode = "subscribers_only"
	RefusedAge             RefusalCode = "age"
	RefusedUnavailable     RefusalCode = "unavailable"
	// RefusedChannelUnknown is a name that Twitch does not know. It is no removed video.
	RefusedChannelUnknown RefusalCode = "channel_unknown"
	RefusedNotLive        RefusalCode = "not_live"
	RefusedCookiesFile    RefusalCode = "cookies_file"
	RefusedRouteDown      RefusalCode = "route_down"
	RefusedUnsupportedURL RefusalCode = "unsupported_url"
	RefusedSectionMissing RefusalCode = "section_missing"
	RefusedNotReady       RefusalCode = "not_ready"
	RefusedFailed         RefusalCode = "failed"
)

// RefusalCodes lists every reason.
func RefusalCodes() []RefusalCode {
	codes := []RefusalCode{RefusedUnreadable, RefusedLinksLimit, RefusedSubscribersOnly, RefusedChannelUnknown, RefusedSitePaused}
	for _, known := range refusals() {
		codes = append(codes, known.code)
	}
	return append(codes, RefusedFailed)
}

// ErrTooManyEntries reports a link that leads to more videos than one link may
// add.
var ErrTooManyEntries = errors.New("the link leads to too many videos")

// refusals lists what a lookup can fail with. The first match counts.
func refusals() []struct {
	cause error
	code  RefusalCode
} {
	return []struct {
		cause error
		code  RefusalCode
	}{
		{ErrNotReady, RefusedNotReady},
		{domain.ErrBotCheck, RefusedBotCheck},
		{domain.ErrRouteDown, RefusedRouteDown},
		{ErrTooManyEntries, RefusedEntriesLimit},
		{ErrListingTimeout, RefusedListingTimeout},
		{ErrListingBusy, RefusedListingBusy},
		{domain.ErrSiteUnreachable, RefusedUnreachable},
		{context.DeadlineExceeded, RefusedTimeout},
		{domain.ErrLinkNotAllowed, RefusedNotAllowed},
		{domain.ErrUnsafeLink, RefusedUnsafe},
		{domain.ErrMembersOnly, RefusedMembersOnly},
		{domain.ErrAgeRestricted, RefusedAge},
		{domain.ErrUnavailable, RefusedUnavailable},
		{domain.ErrNotLive, RefusedNotLive},
		{domain.ErrSectionMissing, RefusedSectionMissing},
		{domain.ErrCookiesFile, RefusedCookiesFile},
		{domain.ErrUnsupportedURL, RefusedUnsupportedURL},
	}
}

// RefusalOf names the reason why a link has no preview.
func RefusalOf(err error) RefusalCode {
	if errors.As(err, new(*SitePausedError)) {
		return RefusedSitePaused
	}
	for _, known := range refusals() {
		if errors.Is(err, known.cause) {
			return known.code
		}
	}
	return RefusedFailed
}

// refusalFor is RefusalOf with the words of the site: Twitch has subscribers
// instead of members, and its channels are looked up by their name.
func refusalFor(target links.Target, err error) RefusalCode {
	code := RefusalOf(err)
	site, onTwitch := links.Twitch(target.Canonical)
	switch {
	case !onTwitch:
	case code == RefusedMembersOnly:
		return RefusedSubscribersOnly
	case code == RefusedUnavailable && site.Kind == links.TwitchChannel:
		return RefusedChannelUnknown
	}
	return code
}

// RefusedLink is one link, or a line that is none, and why it was refused.
type RefusedLink struct {
	Text string
	Code RefusalCode
	// Total and Archived are set for RefusedEntriesLimit: how many videos the link
	// leads to, and how many of them archive.org has already.
	Total, Archived int
	// Site and Until are set for RefusedSitePaused.
	Site  string
	Until time.Time
}

// LinkList holds the different links of one message or text file and what was
// refused, so that no link disappears without a word.
type LinkList struct {
	Links   []links.Target
	Refused []RefusedLink
	// RefusedCount also counts refusals beyond the ones kept in Refused.
	RefusedCount int

	seen map[string]bool
}

// Empty reports a text without any link.
func (l *LinkList) Empty() bool { return len(l.Links) == 0 && l.RefusedCount == 0 }

// Refuse notes that text was not accepted.
func (l *LinkList) Refuse(text string, code RefusalCode) {
	l.refuse(RefusedLink{Text: text, Code: code})
}

func (l *LinkList) refuse(link RefusedLink) {
	l.RefusedCount++
	if len(l.Refused) >= MaxListedLinks {
		return
	}
	if len(link.Text) > maxRefusedBytes {
		link.Text = strings.ToValidUTF8(link.Text[:maxRefusedBytes], "")
	}
	// A copy, because a part of a file would keep all of it in memory.
	link.Text = strings.Clone(link.Text)
	l.Refused = append(l.Refused, link)
}

// TakeLast removes the last refusal and returns a list with nothing else.
func (l *LinkList) TakeLast() *LinkList {
	last := len(l.Refused) - 1
	taken := &LinkList{Refused: []RefusedLink{l.Refused[last]}, RefusedCount: 1}
	l.Refused = l.Refused[:last]
	l.RefusedCount--
	return taken
}

// RefuseLookup refuses target after its lookup failed with err.
func (l *LinkList) RefuseLookup(target links.Target, err error) {
	refused := RefusedLink{Text: target.Canonical, Code: refusalFor(target, err)}
	if many := (*tooManyVideos)(nil); errors.As(err, &many) {
		refused.Total, refused.Archived = many.total, many.archived
	}
	if paused := (*SitePausedError)(nil); errors.As(err, &paused) {
		refused.Site, refused.Until = paused.Site, paused.Until
	}
	l.refuse(refused)
}

func (l *LinkList) add(target links.Target) {
	switch {
	case l.seen[target.Canonical]:
		return
	case len(l.Links) >= MaxLinks:
		l.Refuse(target.Canonical, RefusedLinksLimit)
		return
	case l.seen == nil:
		l.seen = make(map[string]bool)
	}
	l.seen[target.Canonical] = true
	l.Links = append(l.Links, target)
}

// addWord adds word when it is a link and reports whether it was one.
func (l *LinkList) addWord(word string) bool {
	word = strings.Trim(word, aroundLinks)
	scheme := hasWebScheme(word)
	if !scheme && (len(word) > maxLinkBytes || !strings.HasPrefix(word, "@") && !strings.Contains(word, ".")) {
		return false // decided without the cost of reading it as an address
	}
	if len(word) > maxLinkBytes {
		l.Refuse(word, RefusedUnreadable)
		return true
	}
	target, err := links.Parse(word)
	switch {
	case scheme:
		if err != nil {
			l.Refuse(word, RefusedUnreadable)
			return true
		}
	case err != nil:
		return false
	case !strings.HasPrefix(word, "@") && target.Kind == links.KindOther:
		return false
	}
	l.add(target)
	return true
}

// ParseLinkText finds the links in ordinary text. A word counts as a link when
// it has a web scheme, is an @handle, or names a YouTube host without a scheme.
func ParseLinkText(text string) *LinkList {
	list := &LinkList{}
	for word := range strings.FieldsSeq(text) {
		list.addWord(word)
	}
	return list
}

// ParseLinkFile reads a text with one link per line. Every line must be a link,
// a comment or empty, so a link may omit its scheme.
func ParseLinkFile(data []byte) *LinkList { return parseLinkLines(string(data)) }

// parseLinkLines goes through text without splitting it up first: a list of a
// megabyte would take hundreds of times its size for that.
func parseLinkLines(text string) *LinkList {
	list := &LinkList{}
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(strings.Trim(line, "\ufeff\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		first, words, found := "", 0, false
		for word := range strings.FieldsSeq(line) {
			if words++; words == 1 {
				first = word
			}
			found = list.addWord(word) || found
		}
		if found {
			continue
		}
		if target, ok := bareLink(first, words == 1); ok {
			list.add(target)
		} else {
			list.Refuse(line, RefusedUnreadable)
		}
	}
	return list
}

// bareLink reads a link without its scheme, which is the first word of a line.
// It needs a dot, and also a path when more words follow; otherwise plain text
// such as "Description" would be looked up as a video ID.
func bareLink(word string, alone bool) (links.Target, bool) {
	word = strings.Trim(word, aroundLinks)
	if len(word) > maxLinkBytes || !strings.Contains(word, ".") || !alone && !strings.Contains(word, "/") {
		return links.Target{}, false
	}
	target, err := links.Parse(word)
	return target, err == nil
}

func hasWebScheme(word string) bool {
	scheme, _, found := strings.Cut(word, "://")
	return found && (strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https"))
}

// linkSite is the host name of a link, or fallback.
func linkSite(raw, fallback string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return fallback
}
