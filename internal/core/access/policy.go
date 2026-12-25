package access

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Audience is who may watch a video, as far as the site tells.
type Audience int

// Audiences. Those from Members on are not for everybody.
const (
	// Unstated means that the site says nothing, which is so on most sites.
	Unstated Audience = iota
	// Open means that the site says nothing either, but it has shown the video to
	// a visitor without a login.
	Open
	Public
	Unlisted
	// LoginOnly videos are open to everybody with an account.
	LoginOnly
	Members
	Premium
	// Private also stands for a value that this program does not know: the site
	// did say something, and it was none of the open kinds.
	Private
	// Unclear means that only a request with a login was answered, without a word
	// about who may see the video, and that a request without one brought no
	// answer that could be compared.
	Unclear
)

// AudienceOf reads yt-dlp's availability field.
func AudienceOf(availability string) Audience {
	switch availability {
	case "":
		return Unstated
	case "public":
		return Public
	case "unlisted":
		return Unlisted
	case "needs_auth":
		return LoginOnly
	case "subscriber_only":
		return Members
	case "premium_only":
		return Premium
	default:
		return Private
	}
}

// String returns yt-dlp's name for the audience. Where the site has said nothing
// it is empty, and what may be closed is called private.
func (a Audience) String() string {
	switch a {
	case Unstated, Open:
		return ""
	case Public:
		return "public"
	case Unlisted:
		return "unlisted"
	case LoginOnly:
		return "needs_auth"
	case Members:
		return "subscriber_only"
	case Premium:
		return "premium_only"
	default:
		return "private"
	}
}

// Restricted reports a video that is not for everybody, or may not be.
func (a Audience) Restricted() bool { return a >= Members }

// adultAge is the age limit from which a video counts as age-restricted.
const adultAge = 18

// Content is what is known about a video at the moment it is captured.
type Content struct {
	Site  string
	Video string
	// Channel is the ID the site gives the channel, "" while it is unknown.
	Channel string
	// Source is the watched channel or playlist that led to the video.
	Source   string
	Audience Audience
	AgeLimit int
}

// ContentOf reads the metadata of the video behind link.
func ContentOf(link string, info domain.Info) Content {
	site := siteOf(info.WebpageURL)
	if site == "" {
		site = siteOf(link)
	}
	return Content{
		Site: site, Video: info.ID, Channel: channelOf(site, info),
		Audience: AudienceOf(info.Availability), AgeLimit: info.AgeLimit,
	}
}

// channelOf returns the ID of the channel. yt-dlp gives none for recordings and
// streams on Twitch, only the name in the address of the channel.
func channelOf(site string, info domain.Info) string {
	if info.ChannelID == "" && site == twitchSite {
		return strings.ToLower(info.UploaderID)
	}
	return info.ChannelID
}

const twitchSite = "twitch.tv"

// ContentOfError reads what a refusal tells about a video. refused is false for
// an error that has other reasons.
func ContentOfError(err error) (content Content, refused bool) {
	switch {
	case errors.Is(err, domain.ErrMembersOnly):
		return Content{Audience: Members}, true
	case errors.Is(err, domain.ErrPrivateContent):
		return Content{Audience: Private}, true
	case errors.Is(err, domain.ErrAgeRestricted):
		return Content{AgeLimit: adultAge}, true
	case errors.Is(err, domain.ErrLoginRequired):
		return Content{Audience: LoginOnly}, true
	default:
		return Content{}, false
	}
}

// closed reports a video that is certainly not for everybody. Only the site can
// change that, by calling it public or unlisted.
func (c Content) closed() bool { return c.Audience.Restricted() && c.Audience != Unclear }

// Then adds what a later answer says. The later answer counts, but only one that
// calls the video open to everybody opens what an earlier one closed.
func (c Content) Then(later Content) Content {
	if later.Audience == Unstated || c.closed() && later.Audience == LoginOnly {
		later.Audience = c.Audience
	}
	later.AgeLimit = max(later.AgeLimit, c.AgeLimit)
	later.Site = first(later.Site, c.Site)
	later.Video = first(later.Video, c.Video)
	later.Channel = first(later.Channel, c.Channel)
	later.Source = first(later.Source, c.Source)
	return later
}

// Use says what the login of a request may see. The zero value is a request
// without a login.
type Use struct {
	Login, AgeVerified, Member bool
}

// Everything is the use for a cookies file that the operator configured or named
// on the command line. Nothing is known about it but that the site served the
// video with it.
func Everything() Use { return Use{Login: true, AgeVerified: true, Member: true} }

// Ruling is the choice that applies to one video that is not for everybody.
type Ruling struct {
	Mode domain.MembersMode
	// Confirmed says that a confirmation covers exactly this video.
	Confirmed bool
}

// Action is what happens with a video.
type Action string

// Actions. The zero value permits nothing.
const (
	// Publish allows the upload to archive.org.
	Publish Action = "publish"
	// KeepPrivate stores the item on the server only.
	KeepPrivate Action = "keep_private"
	// Wait needs a login session first.
	Wait Action = "needs_session"
	// Skip leaves the video alone.
	Skip Action = "skip"
)

// Decision is the answer of the policy.
type Decision struct {
	Action Action
	// Need is set for Wait.
	Need domain.SessionNeed
	// Audience is why a video is skipped or kept.
	Audience Audience
}

// Decide is the policy. It decides from what is known now about the video, from
// what the login of the request may see, and from the administrator's choice.
func Decide(content Content, use Use, ruling Ruling) Decision {
	decision := Decision{Audience: content.Audience}
	need, closed := content.need(), content.Audience.Restricted()
	switch {
	case closed && ruling.Mode != domain.MembersKeepPrivate && ruling.Mode != domain.MembersPublish:
		decision.Action = Skip
	case need.Member && !use.Member, need.AgeVerified && !use.AgeVerified,
		content.Audience == LoginOnly && !use.Login:
		decision.Action, decision.Need = Wait, need
	case closed && (ruling.Mode != domain.MembersPublish || !ruling.Confirmed):
		decision.Action = KeepPrivate
	default:
		decision.Action = Publish
	}
	return decision
}

// need returns what a login must be able to do for a video. Where nobody can
// tell who may see it, the login that has reached it is good enough.
func (c Content) need() domain.SessionNeed {
	return domain.SessionNeed{
		AgeVerified: c.AgeLimit >= adultAge, Member: c.closed(), Channel: c.Channel,
	}
}

// Err returns why the video is not archived now, or nil when it is, also when
// it is only kept on the server.
func (d Decision) Err(site string) error {
	switch d.Action {
	case Publish, KeepPrivate:
		return nil
	case Wait:
		return &domain.SessionNeededError{Site: site, Need: d.Need, Cause: needCause(d.Need)}
	}
	switch d.Audience {
	case Private:
		return errors.Join(domain.ErrPrivateContent, domain.ErrMembersOnly)
	case Premium:
		return fmt.Errorf("%w (premium)", domain.ErrMembersOnly)
	case Unclear:
		return domain.ErrAccessUnclear
	default:
		return domain.ErrMembersOnly
	}
}

func needCause(need domain.SessionNeed) error {
	switch {
	case need.Member:
		return domain.ErrMembersOnly
	case need.AgeVerified:
		return domain.ErrAgeRestricted
	default:
		return domain.ErrLoginRequired
	}
}

// RulingFor finds the choice for a video: that of a confirmed video, of its
// channel, of the watched source that led to it, or the general one.
//
// Only the channel that the site itself names can make a video public. A watched
// source may be a playlist with videos of other people, and the general choice
// is about nobody in particular; for them publishing means keeping.
//
// Of a confirmed video and a choice against publishing its channel, the later
// one counts.
func RulingFor(rules domain.MembersRules, content Content) Ruling {
	rule, found := findRule(rules, content.Site, content.Channel)
	if found && rule.Mode == domain.MembersPublish &&
		!confirmedAt(rules, domain.ConfirmChannel, content.Site, content.Channel).IsZero() {
		return Ruling{Mode: domain.MembersPublish, Confirmed: true}
	}
	if !found {
		rule, found = findRule(rules, content.Site, content.Source)
	}
	at := confirmedAt(rules, domain.ConfirmVideo, content.Site, content.Video)
	if !at.IsZero() && (!found || rule.Mode == domain.MembersPublish || at.After(rule.ChangedAt)) {
		return Ruling{Mode: domain.MembersPublish, Confirmed: true}
	}
	if !found {
		rule, found = generalRule(rules)
	}
	if found && (rule.Mode == domain.MembersKeepPrivate || rule.Mode == domain.MembersPublish) {
		return Ruling{Mode: domain.MembersKeepPrivate}
	}
	return Ruling{Mode: domain.MembersSkip}
}

// MayMatter reports whether it is worth a request with a session to find out
// more about a refused video: its channel may still be unknown, and only some
// channels are wanted.
func MayMatter(rules domain.MembersRules, content Content) bool {
	if RulingFor(rules, content).Mode != domain.MembersSkip {
		return true
	}
	if content.Channel != "" {
		return false
	}
	for _, rule := range rules.Rules {
		if rule.Site == content.Site && rule.Channel != "" && rule.Mode != domain.MembersSkip {
			return true
		}
	}
	return false
}

func findRule(rules domain.MembersRules, site, channel string) (domain.MembersRule, bool) {
	if site == "" || channel == "" {
		return domain.MembersRule{}, false
	}
	for _, rule := range rules.Rules {
		if rule.Site == site && rule.Channel == channel {
			return rule, true
		}
	}
	return domain.MembersRule{}, false
}

func generalRule(rules domain.MembersRules) (domain.MembersRule, bool) {
	for _, rule := range rules.Rules {
		if rule.Site == "" && rule.Channel == "" {
			return rule, true
		}
	}
	return domain.MembersRule{}, false
}

// confirmedAt returns the time of the last confirmation that stands, or the zero
// time.
func confirmedAt(rules domain.MembersRules, scope domain.ConfirmationScope, site, target string) time.Time {
	var last time.Time
	for _, confirmation := range rules.Confirmations {
		if confirmation.Covers(scope, site, target) && confirmation.ConfirmedAt.After(last) {
			last = confirmation.ConfirmedAt
		}
	}
	return last
}

// siteOf returns the host of a link in the form sessions and choices use, or ""
// when there is none.
func siteOf(link string) string {
	parsed, err := url.Parse(link)
	if err != nil || parsed.Hostname() == "" {
		return ""
	}
	site, err := domain.NormalizeSite(parsed.Hostname())
	if err != nil {
		return ""
	}
	return site
}

func first(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
