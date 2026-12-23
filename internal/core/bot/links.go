package bot

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// aroundLinks are characters that people put around a link in a text.
const aroundLinks = "<>()[]{}.,!?;:'\"\ufeff"

// linkList holds the different links of one message or text file and what was
// refused, so that no link disappears without a word.
type linkList struct {
	links   []links.Target
	seen    map[string]bool
	refused []refusedLink
	// refusedCount also counts refusals beyond the ones kept for the reply.
	refusedCount int
	// stopped holds the sites that asked for a bot check. They get no further
	// request for this list.
	stopped map[string]bool
}

// refusedLink is one link or line and the message key of the reason.
type refusedLink struct {
	text   string
	reason string
}

func (l *linkList) empty() bool { return len(l.links) == 0 && l.refusedCount == 0 }

func (l *linkList) refuse(text, reason string) {
	l.refusedCount++
	if len(l.refused) < maxListedLinks {
		l.refused = append(l.refused, refusedLink{text: text, reason: reason})
	}
}

// refuseLookup refuses target after its lookup failed with err.
func (l *linkList) refuseLookup(target links.Target, err error) {
	if errors.Is(err, domain.ErrBotCheck) {
		if l.stopped == nil {
			l.stopped = make(map[string]bool)
		}
		l.stopped[telegramSite(target.Canonical, "")] = true
	}
	l.refuse(target.Canonical, refusalKey(err))
}

// siteStopped refuses target and returns true when its site asked for a bot
// check before.
func (l *linkList) siteStopped(target links.Target) bool {
	if !l.stopped[telegramSite(target.Canonical, "")] {
		return false
	}
	l.refuse(target.Canonical, refusalKey(domain.ErrBotCheck))
	return true
}

func (l *linkList) add(target links.Target) {
	switch {
	case l.seen[target.Canonical]:
		return
	case len(l.links) >= maxTelegramLinks:
		l.refuse(target.Canonical, "bot.links_limit")
		return
	case l.seen == nil:
		l.seen = make(map[string]bool)
	}
	l.seen[target.Canonical] = true
	l.links = append(l.links, target)
}

// messageLinks finds the links in ordinary text. A word counts as a link when it
// has a web scheme, is an @handle, or names a YouTube host without a scheme.
func messageLinks(text string) *linkList {
	list := &linkList{}
	for _, word := range strings.Fields(text) {
		list.addWord(word)
	}
	return list
}

// addWord adds word when it is a link and reports whether it was one.
func (l *linkList) addWord(word string) bool {
	word = strings.Trim(word, aroundLinks)
	target, err := links.Parse(word)
	switch {
	case hasWebScheme(word):
		if err != nil {
			l.refuse(word, "bot.link_unreadable")
			return true
		}
	case err != nil:
		return false
	case !strings.HasPrefix(word, "@") && (target.Kind == links.KindOther || !strings.Contains(word, ".")):
		return false
	}
	l.add(target)
	return true
}

// bareLink reads a link without its scheme from the start of a line. It needs a
// dot, and also a path when more words follow; otherwise plain text such as
// "Description" would be looked up as a video ID.
func bareLink(words []string) (links.Target, bool) {
	word := strings.Trim(words[0], aroundLinks)
	if !strings.Contains(word, ".") || (len(words) > 1 && !strings.Contains(word, "/")) {
		return links.Target{}, false
	}
	target, err := links.Parse(word)
	return target, err == nil
}

func hasWebScheme(word string) bool {
	scheme, _, found := strings.Cut(word, "://")
	return found && (strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https"))
}

// documentLinks reads a text file with one link per line. Every line must be a
// link, a comment or empty, so a link may omit its scheme.
func documentLinks(data []byte) *linkList {
	list := &linkList{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.Trim(line, "\ufeff\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		found := false
		words := strings.Fields(line)
		for _, word := range words {
			found = list.addWord(word) || found
		}
		if found {
			continue
		}
		if target, ok := bareLink(words); ok {
			list.add(target)
		} else {
			list.refuse(line, "bot.link_unreadable")
		}
	}
	return list
}

// openLinks sends one preview per link, or one for all when there are more
// links than a user may have previews.
func (b *Bot) openLinks(ctx context.Context, user User, chatID int64, lang string, list *linkList) error {
	if len(list.links) > b.maxPreviews {
		return b.openList(ctx, user, chatID, lang, list)
	}
	for _, target := range list.links {
		if list.siteStopped(target) {
			continue
		}
		if !b.reservePreview(user.ID) {
			list.refuse(target.Canonical, "bot.preview_limit")
			continue
		}
		preview, err := b.preview(ctx, user, chatID, target.Canonical, lang)
		if err != nil {
			b.releasePreviewReservation(user.ID)
			list.refuseLookup(target, err)
			continue
		}
		if err := b.showPreview(ctx, preview, 0); err != nil {
			return err
		}
	}
	return b.reportRefused(ctx, chatID, lang, list)
}

// openList checks every link and offers all of them behind one confirmation.
func (b *Bot) openList(ctx context.Context, user User, chatID int64, lang string, list *linkList) error {
	if !b.reservePreview(user.ID) {
		return b.sendText(ctx, chatID, b.t(lang, "bot.preview_limit"))
	}
	reserved := true
	defer func() {
		if reserved {
			b.releasePreviewReservation(user.ID)
		}
	}()
	messageID, err := b.client.Send(ctx, chatID, ports.TelegramMessage{
		Text: b.t(lang, "bot.list_checking", map[string]string{"count": strconv.Itoa(len(list.links))}),
	})
	if err != nil {
		return err
	}
	preview, err := b.previewList(ctx, user, chatID, lang, list)
	if err != nil {
		// The server is stopping; do not leave a message that promises a preview.
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopMessageTimeout)
		defer cancel()
		_ = b.editMessage(stopCtx, chatID, messageID,
			ports.TelegramMessage{Text: b.t(lang, "bot.list_interrupted")})
		return err
	}
	if preview.LinksAccepted == 0 {
		if err := b.replaceMessage(ctx, chatID, messageID,
			ports.TelegramMessage{Text: b.t(lang, "bot.list_none")}); err != nil {
			return err
		}
		return b.reportRefused(ctx, chatID, lang, list)
	}
	reserved = false
	if err := b.showPreview(ctx, preview, messageID); err != nil {
		return err
	}
	return b.reportRefused(ctx, chatID, lang, list)
}

// previewList looks up the links one after another, so that a long list does
// not flood a site, and moves the ones that cannot be archived to list.refused.
func (b *Bot) previewList(
	ctx context.Context,
	user User,
	chatID int64,
	lang string,
	list *linkList,
) (*telegramPreview, error) {
	preview, err := b.newPreview(user, chatID, lang)
	if err != nil {
		return nil, err
	}
	preview.Links = len(list.links) + list.refusedCount
	listCtx, cancel := context.WithTimeout(ctx, listTimeoutLinks*b.resolveTimeout)
	defer cancel()
	for _, target := range list.links {
		if list.siteStopped(target) {
			continue
		}
		found, err := b.resolveLink(listCtx, user, target)
		if err == nil {
			err = preview.add(found)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			list.refuseLookup(target, err)
			continue
		}
		preview.LinksAccepted++
	}
	preview.CreatedAt = b.now()
	return preview, nil
}

// showPreview makes the buttons work and then shows them, in place of an
// existing message when messageID is set. It uses up the caller's reservation.
func (b *Bot) showPreview(ctx context.Context, preview *telegramPreview, messageID int64) error {
	b.addPreview(preview)
	b.releasePreviewReservation(preview.UserID)
	message := telegramBoundedMessage(b.previewMessage(preview.Language, preview))
	if messageID != 0 && b.client.Edit(ctx, preview.ChatID, messageID, message) == nil {
		b.setPreviewMessage(preview.Token, messageID)
		return nil
	}
	messageID, err := b.client.Send(ctx, preview.ChatID, message)
	if err != nil {
		b.dropPreview(preview.Token)
		return err
	}
	b.setPreviewMessage(preview.Token, messageID)
	return nil
}

// reportRefused names every link that was not accepted and the reason.
func (b *Bot) reportRefused(ctx context.Context, chatID int64, lang string, list *linkList) error {
	if list.refusedCount == 0 {
		return nil
	}
	lines := []string{b.t(lang, "bot.refused", map[string]string{"count": strconv.Itoa(list.refusedCount)})}
	for _, refused := range list.refused {
		lines = append(lines, b.t(lang, "bot.refused_line", map[string]string{
			"link": botURL(refused.text),
			"reason": b.t(lang, refused.reason, map[string]string{
				"links": strconv.Itoa(maxTelegramLinks), "videos": strconv.Itoa(b.maxEntries),
			}),
		}))
	}
	if more := list.refusedCount - len(list.refused); more > 0 {
		lines = append(lines, b.moreText(lang, more))
	}
	return b.sendText(ctx, chatID, strings.Join(lines, "\n\n"))
}

// refusalKey is the message that explains why a link has no preview.
func refusalKey(err error) string {
	reasons := []struct {
		cause error
		key   string
	}{
		{domain.ErrBotCheck, "bot.preview_blocked"},
		{errTelegramEntriesLimit, "bot.entries_limit"},
		{context.DeadlineExceeded, "bot.preview_timeout"},
		{domain.ErrLinkNotAllowed, "bot.link_not_allowed"},
		{domain.ErrUnsafeLink, "bot.link_unsafe"},
		{domain.ErrMembersOnly, "bot.reason_members_only"},
		{domain.ErrAgeRestricted, "bot.reason_age"},
		{domain.ErrUnavailable, "bot.reason_unavailable"},
		{domain.ErrUnsupportedURL, "bot.reason_unsupported_url"},
	}
	for _, reason := range reasons {
		if errors.Is(err, reason.cause) {
			return reason.key
		}
	}
	return "bot.preview_failed"
}
