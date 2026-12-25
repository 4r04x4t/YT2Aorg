package bot

import (
	"context"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// refusedPreviewLimit marks a link that got no preview of its own because the
// user has too many of them.
const refusedPreviewLimit app.RefusalCode = "preview_limit"

// openLinks sends one preview per link, or one for all when there are more
// links than a user may have previews.
func (b *Bot) openLinks(ctx context.Context, user User, chatID int64, lang string, list *app.LinkList) error {
	if len(list.Links) > b.intake.Bounds().Previews {
		return b.openList(ctx, user, chatID, lang, list)
	}
	archived, err := b.intake.ArchivedLinks(ctx, user.actor(), list.Links)
	if err != nil {
		return err
	}
	for _, target := range list.Links {
		if job, cut := archived.Parts[target.Canonical]; cut && user.actor().MayManage(job.UserID) {
			if err := b.sendCutOff(ctx, chatID, lang, job); err != nil {
				return err
			}
			continue
		}
		if page := archived.Pages[target.Canonical]; page != "" {
			this := app.ArchivedEntries{Pages: map[string]string{target.Canonical: page}}
			if err := b.sendText(ctx, chatID, b.archivedText(lang, this, 1)); err != nil {
				return err
			}
			continue
		}
		if b.intake.Reserve(user.actor()) != nil {
			list.Refuse(target.Canonical, refusedPreviewLimit)
			continue
		}
		if err := b.openLink(ctx, user, chatID, lang, list, target); err != nil {
			return err
		}
	}
	return b.reportRefused(ctx, user, chatID, lang, list)
}

// openLink looks one link up and shows its preview. The caller has reserved one.
func (b *Bot) openLink(ctx context.Context, user User, chatID int64, lang string, list *app.LinkList, target links.Target) error {
	endNotice := b.announceListing(ctx, chatID, lang, target)
	preview, err := b.intake.Lookup(ctx, user.actor(), target)
	notice := endNotice()
	switch {
	case err != nil:
		b.intake.Release(user.actor())
		list.RefuseLookup(target, err)
		if notice != 0 && len(list.Refused) == list.RefusedCount {
			return b.replaceMessage(ctx, chatID, notice, ports.TelegramMessage{Text: b.refusedText(lang, user, list.TakeLast())})
		}
		return nil
	case preview.Open() == 0:
		b.intake.Release(user.actor())
		text := b.archivedText(lang, preview.Archived, len(preview.Entries))
		return b.replaceMessage(ctx, chatID, notice, ports.TelegramMessage{Text: text})
	}
	return b.showPreview(ctx, chatID, lang, preview, notice)
}

// openList checks every link and offers all of them behind one confirmation.
func (b *Bot) openList(ctx context.Context, user User, chatID int64, lang string, list *app.LinkList) error {
	if b.intake.Reserve(user.actor()) != nil {
		return b.sendText(ctx, chatID, b.t(lang, "bot.preview_limit"))
	}
	reserved := true
	defer func() {
		if reserved {
			b.intake.Release(user.actor())
		}
	}()
	messageID, err := b.client.Send(ctx, chatID, ports.TelegramMessage{
		Text: b.t(lang, "bot.list_checking", map[string]string{"count": strconv.Itoa(len(list.Links))}),
	})
	if err != nil {
		return err
	}
	preview, err := b.intake.LookupList(ctx, user.actor(), list, nil)
	if err != nil {
		// The server is stopping; do not leave a message that promises a preview.
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopMessageTimeout)
		defer cancel()
		_ = b.editMessage(stopCtx, chatID, messageID,
			ports.TelegramMessage{Text: b.t(lang, "bot.list_interrupted")})
		return err
	}
	if preview.Open() == 0 {
		text := b.t(lang, "bot.list_none")
		if preview.LinksAccepted > 0 {
			text = b.archivedText(lang, preview.Archived, len(preview.Entries))
		}
		if err := b.replaceMessage(ctx, chatID, messageID, ports.TelegramMessage{Text: text}); err != nil {
			return err
		}
		return b.reportRefused(ctx, user, chatID, lang, list)
	}
	reserved = false
	if err := b.showPreview(ctx, chatID, lang, preview, messageID); err != nil {
		return err
	}
	return b.reportRefused(ctx, user, chatID, lang, list)
}

// showPreview makes the buttons work and then shows them, in place of an
// existing message when messageID is set. It uses up the caller's reservation.
func (b *Bot) showPreview(ctx context.Context, chatID int64, lang string, preview *app.Preview, messageID int64) error {
	message := telegramBoundedMessage(b.previewMessage(lang, preview))
	// Even an immediate tap must find the preview.
	b.intake.Keep(preview)
	if messageID != 0 && b.client.Edit(ctx, chatID, messageID, message) == nil {
		b.setPreviewMessage(preview.Token, messageID)
		return nil
	}
	messageID, err := b.client.Send(ctx, chatID, message)
	if err != nil {
		b.intake.Drop(preview.Token)
		return err
	}
	b.setPreviewMessage(preview.Token, messageID)
	return nil
}

// reportRefused names every link that was not accepted and the reason.
func (b *Bot) reportRefused(ctx context.Context, user User, chatID int64, lang string, list *app.LinkList) error {
	if list.RefusedCount == 0 {
		return nil
	}
	return b.sendText(ctx, chatID, b.refusedText(lang, user, list))
}

func (b *Bot) refusedText(lang string, user User, list *app.LinkList) string {
	lines := []string{b.t(lang, "bot.refused", map[string]string{"count": strconv.Itoa(list.RefusedCount)})}
	for _, refused := range list.Refused {
		args := b.refusalArgs(lang, refused)
		reason := b.t(lang, refusalKey(refused), args)
		for _, step := range refusalSteps(refused.Code, user) {
			reason += "\n\n" + b.t(lang, step, args)
		}
		lines = append(lines, b.t(lang, "bot.refused_line", map[string]string{"link": botURL(refused.Text), "reason": reason}))
	}
	if more := list.RefusedCount - len(list.Refused); more > 0 {
		lines = append(lines, b.moreText(lang, more))
	}
	return strings.Join(lines, "\n\n")
}

func (b *Bot) refusalArgs(lang string, refused app.RefusedLink) map[string]string {
	return map[string]string{
		"links": strconv.Itoa(app.MaxLinks), "videos": strconv.Itoa(b.intake.Bounds().EntriesPerLink), "url": botURL(refused.Text),
		"collection": firstNonempty(b.intake.Defaults.Collection, b.t(lang, "bot.collection_placeholder")),
		// A command must work as it is, so it has a collection that everybody may use.
		"server_collection": firstNonempty(b.intake.Defaults.Collection, "opensource_movies"),
		"total":             strconv.Itoa(refused.Total), "archived": strconv.Itoa(refused.Archived),
		"left": strconv.Itoa(refused.Total - refused.Archived),
		"site": botURL(refused.Site), "time": b.timeLeft(lang, refused.Until),
	}
}

// refusalKey is the message that explains why a link has no preview.
func refusalKey(refused app.RefusedLink) string {
	keys := map[app.RefusalCode]string{
		refusedPreviewLimit:        "bot.preview_limit",
		app.RefusedUnreadable:      "bot.link_unreadable",
		app.RefusedLinksLimit:      "bot.links_limit",
		app.RefusedEntriesLimit:    "bot.entries_limit",
		app.RefusedListingTimeout:  "bot.listing_timeout",
		app.RefusedListingBusy:     "bot.listing_busy",
		app.RefusedBotCheck:        "bot.preview_blocked",
		app.RefusedSitePaused:      "bot.preview_site_paused",
		app.RefusedUnreachable:     "bot.preview_unreachable",
		app.RefusedTimeout:         "bot.preview_timeout",
		app.RefusedNotAllowed:      "bot.link_not_allowed",
		app.RefusedUnsafe:          "bot.link_unsafe",
		app.RefusedMembersOnly:     "bot.reason_members_only",
		app.RefusedSubscribersOnly: "bot.reason_subscribers_only",
		app.RefusedAge:             "bot.reason_age",
		app.RefusedUnavailable:     "bot.reason_unavailable",
		app.RefusedChannelUnknown:  "bot.twitch_channel_unknown",
		app.RefusedNotLive:         "bot.preview_not_live",
		app.RefusedSectionMissing:  "bot.section_missing",
		app.RefusedCookiesFile:     "bot.reason_cookies_file",
		app.RefusedRouteDown:       "bot.reason_route_down",
		app.RefusedUnsupportedURL:  "bot.reason_unsupported_url",
		app.RefusedNotReady:        "bot.not_ready",
	}
	if refused.Code == app.RefusedEntriesLimit && refused.Archived > 0 {
		return "bot.entries_limit_archived"
	}
	if key, known := keys[refused.Code]; known {
		return key
	}
	return "bot.preview_failed"
}

// refusalSteps are the messages that tell what the user can do instead. A channel that
// is too large for a preview gets the commands that archive it all the same.
func refusalSteps(code app.RefusalCode, user User) []string {
	admin := ""
	switch code {
	case app.RefusedEntriesLimit:
		admin = "bot.entries_limit_admin"
	case app.RefusedListingTimeout:
		admin = "bot.listing_timeout_admin"
	default:
		return nil
	}
	if user.Role != RoleAdmin {
		return []string{"bot.entries_limit_watch"}
	}
	return []string{"bot.entries_limit_watch", admin}
}

// notReady answers when links cannot be looked up yet, and reports whether it
// did.
func (b *Bot) notReady(ctx context.Context, chatID int64, lang string) (bool, error) {
	if b.intake.Ready() {
		return false, nil
	}
	return true, b.sendText(ctx, chatID, b.t(lang, "bot.not_ready"))
}
