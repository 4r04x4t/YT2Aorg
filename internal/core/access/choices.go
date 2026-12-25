package access

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var (
	// ErrAdminOnly reports something that only an administrator may do.
	ErrAdminOnly = errors.New("only an administrator may do this")
	// ErrConfirmationNeeded reports that publishing needs a confirmation first.
	ErrConfirmationNeeded = errors.New("publishing needs a confirmation")
	// ErrStatement reports a confirmation of another text than the one that is
	// asked for.
	ErrStatement = errors.New("this is not the statement that has to be confirmed")
	// ErrNotOneChannel reports a confirmation for something that is neither one
	// channel nor one video.
	ErrNotOneChannel = errors.New("only one channel or one video can be confirmed")
	// ErrUnknownMode reports a choice that does not exist.
	ErrUnknownMode = errors.New("unknown choice for members-only videos")
)

// Actor is the person who makes a choice. The zero value may do nothing.
type Actor struct {
	Owner domain.Owner
	Admin bool
	// Name and Interface are recorded with a confirmation, for example
	// "Telegram user 123" and "bot".
	Name      string
	Interface string
}

func (a Actor) checkAdmin() error {
	if _, known := a.Owner.ID(); !known || !a.Admin || a.Name == "" {
		return ErrAdminOnly
	}
	return nil
}

// Target is what a choice or a confirmation is about: a channel, a watched
// source, a video, or, as the zero value, everything without its own choice.
type Target struct {
	Site    string
	Channel string
	Video   string
	// Title is only shown.
	Title string
}

// watchedPrefix marks the IDs that the channel list gives to sources that are
// not YouTube channels, such as playlists.
const watchedPrefix = "site-"

// watchedTwitchPrefix precedes the name of a channel on Twitch in that list.
const watchedTwitchPrefix = "twitch-"

// ParseTarget reads what a user writes for a channel: "all", the ID of a YouTube
// channel or a link with it, the ID of a watched source, also of one on Twitch, the
// link of a channel on Twitch, or the host of another site and the ID that yt-dlp reports for the
// channel there, as in "vimeo.com/user1".
func ParseTarget(raw string) (Target, error) {
	text := strings.TrimSpace(raw)
	refuse := fmt.Errorf("%w: %q", ErrNotOneChannel, raw)
	if strings.EqualFold(text, "all") {
		return Target{}, nil
	}
	if target, ok := watchedTarget(text); ok {
		return target, nil
	}
	if parsed, err := links.Parse(text); err == nil && parsed.ChannelID != "" {
		return Target{Site: "youtube.com", Channel: parsed.ChannelID}, nil
	}
	if youtubeChannelID(text) {
		return Target{Site: "youtube.com", Channel: text}, nil
	}
	if _, rest, isLink := strings.Cut(text, "://"); isLink {
		text = rest
	}
	host, id, found := strings.Cut(text, "/")
	site, err := domain.NormalizeSite(host)
	if site == twitchSite {
		// The name in the address; what follows is a tab of the channel's page.
		id, _, _ = strings.Cut(strings.ToLower(id), "?")
		id, _, _ = strings.Cut(id, "/")
	}
	if !found || err != nil || site == "youtube.com" || !validChannelID(id) || site == twitchSite && id == "videos" {
		return Target{}, refuse
	}
	return Target{Site: site, Channel: id}, nil
}

// watchedTarget reads the ID that the channel list gives to a source which is no
// YouTube channel.
func watchedTarget(id string) (target Target, ok bool) {
	if strings.HasPrefix(id, watchedPrefix) {
		return Target{Channel: id}, validChannelID(id)
	}
	name, onTwitch := strings.CutPrefix(id, watchedTwitchPrefix)
	return Target{Site: twitchSite, Channel: name}, onTwitch && validChannelID(name)
}

// MayNotApply reports that nothing is known about whether yt-dlp names the
// channel of a video on the target's site. A choice for a channel there may
// never apply; then the general one does.
func (t Target) MayNotApply() bool {
	return t.Channel != "" && t.Site != "" && t.Site != "youtube.com" && t.Site != twitchSite &&
		!strings.HasPrefix(t.Channel, watchedPrefix)
}

func youtubeChannelID(id string) bool {
	return len(id) == 24 && strings.HasPrefix(id, "UC") && validChannelID(id)
}

// Choices records what happens with videos that are not for everybody.
type Choices struct {
	Store ports.MembersRuleStore
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
}

// Statement returns the text that has to be confirmed before anything of target
// is published. It names the channel or the video.
func (c *Choices) Statement(lang string, target Target) string {
	bundle, err := i18n.Load()
	if err != nil {
		return "" // cannot be confirmed
	}
	key, id := "access.statement_channel", target.Channel
	if target.Video != "" {
		key, id = "access.statement_video", target.Video
	}
	return bundle.T(lang, key, map[string]string{"site": target.Site, "id": id, "title": oneLine(target.Title)})
}

// oneLine makes foreign text safe to show and to record.
func oneLine(text string) string {
	text = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, text)
	runes := []rune(strings.Join(strings.Fields(text), " "))
	return string(runes[:min(len(runes), 200)])
}

// All returns every choice and confirmation.
func (c *Choices) All(ctx context.Context) (domain.MembersRules, error) {
	return c.Store.MembersRules(ctx)
}

// Choose sets what happens with the videos of target. Leaving
// domain.MembersPublish withdraws the confirmation of the channel. What is
// already on archive.org stays there.
func (c *Choices) Choose(ctx context.Context, actor Actor, target Target, mode domain.MembersMode) error {
	if err := actor.checkAdmin(); err != nil {
		return err
	}
	switch mode {
	case domain.MembersSkip, domain.MembersKeepPrivate:
	case domain.MembersPublish:
		return ErrConfirmationNeeded
	default:
		return ErrUnknownMode
	}
	userID, _ := actor.Owner.ID()
	return c.Store.SetMembersRule(ctx, domain.MembersRule{
		Site: target.Site, Channel: target.Channel, Mode: mode, ChangedBy: userID, ChangedAt: c.now(),
	}, nil)
}

// Withdraw ends a confirmation, named by its ID. What it was about is no longer
// published; what is already on archive.org stays there. It fails with
// domain.ErrConfirmationNotFound when none with this ID stands.
func (c *Choices) Withdraw(ctx context.Context, actor Actor, id string) (domain.Confirmation, error) {
	if err := actor.checkAdmin(); err != nil {
		return domain.Confirmation{}, err
	}
	withdrawn, err := c.Store.WithdrawConfirmation(ctx, id, c.now())
	if err != nil {
		return domain.Confirmation{}, fmt.Errorf("withdraw the confirmation: %w", err)
	}
	return withdrawn, nil
}

// Publish records that actor has confirmed the statement for one channel or one
// video. From then on its videos may be published. statement is the text that
// was shown, exactly as Statement returned it for lang.
func (c *Choices) Publish(ctx context.Context, actor Actor, target Target, lang, statement string) (domain.Confirmation, error) {
	if err := actor.checkAdmin(); err != nil {
		return domain.Confirmation{}, err
	}
	scope, id := domain.ConfirmChannel, target.Channel
	if target.Video != "" {
		scope, id = domain.ConfirmVideo, target.Video
	}
	if target.Site == "" || id == "" || scope == domain.ConfirmChannel && strings.HasPrefix(id, watchedPrefix) {
		return domain.Confirmation{}, ErrNotOneChannel
	}
	if statement == "" || statement != c.Statement(lang, target) {
		return domain.Confirmation{}, ErrStatement
	}
	proofID, err := randomID()
	if err != nil {
		return domain.Confirmation{}, err
	}
	userID, _ := actor.Owner.ID()
	now := c.now()
	proof := domain.Confirmation{
		ID: proofID, Scope: scope, Site: target.Site, Target: id, Statement: statement, Language: lang,
		UserID: userID, UserName: actor.Name, Interface: actor.Interface, ConfirmedAt: now,
	}
	if scope == domain.ConfirmVideo {
		err = c.Store.ConfirmVideo(ctx, proof)
	} else {
		err = c.Store.SetMembersRule(ctx, domain.MembersRule{
			Site: target.Site, Channel: id, Mode: domain.MembersPublish,
			Confirmation: proofID, ChangedBy: userID, ChangedAt: now,
		}, &proof)
	}
	if err != nil {
		return domain.Confirmation{}, fmt.Errorf("record the confirmation: %w", err)
	}
	return proof, nil
}

func (c *Choices) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}
