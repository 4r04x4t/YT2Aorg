package ytdlp

import (
	"regexp"
	"slices"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Who may see a video that the site refuses (ADR-0018)
//
// A login may open a video that is not for everybody, and most sites then say
// nothing about it any more. The refusal of the request without a login can be
// the only sign. So a text that asks for a login stands for a video that is open
// to every account only when it is known to say just that. Every other one
// counts as closed: the video is kept or skipped, never published by mistake.

// refusal reads a refusal in error text that Classify has normalized. site is
// the name of yt-dlp's extractor. nil means that the text refuses nobody.
func refusal(site, text string) error {
	if otherError.MatchString(text) {
		return nil
	}
	reason, asksForLogin := cutLoginHint(text)
	switch {
	case membersText.MatchString(reason):
		return domain.ErrMembersOnly
	case privateText.MatchString(reason):
		return domain.ErrPrivateContent
	case ageText.MatchString(reason):
		return domain.ErrAgeRestricted
	case everyAccountText.MatchString(reason),
		registeredText.MatchString(reason) && slices.Contains(freeAccountSites(), site):
		return domain.ErrLoginRequired
	case asksForLogin, registeredText.MatchString(reason), loginText.MatchString(reason):
		return domain.ErrAccountsOnly
	default:
		return nil
	}
}

// These patterns match normalized (lowercase) text without URLs.
var (
	// otherError is a request that failed on the way, whose text only names the
	// request ("Unable to download subscription info"), and YouTube's doubt about
	// the account of the cookies.
	otherError = regexp.MustCompile(`unable to download [^\n]*(?:http error 5\d\d|timed out|\(caused by)|` +
		`if you are not downloading private content`)

	membersText = regexp.MustCompile(`premium|subscriber_only|join this channel|` +
		`\b(?:members?|membership|subscrib(?:e|er|ers|ed)|subscriptions?|patrons?|supporters?|vip)\b|` +
		`\b(?:purchased?|paid|pay|payment|ppv|rent|rental|rented|tickets?)\b|\bnot free\b|\btv providers?\b`)

	privateText = regexp.MustCompile(`\bprivate\b|\bprotected (?:tweet|post|account)|\bnot authori[sz]ed\b|` +
		`\b(?:no|not have) permissions?\b|\bhave permissions? to\b|\bnot have (?:any |the )?access\b|\bthat has access\b|` +
		`\bwho follow\b|\bfriends\b|\b(?:been|be) approved\b|\bits owner\b|\bnot have [^.\n]*\baccess to\b`)

	ageText = regexp.MustCompile(`sign in to confirm your age|age-restricted|inappropriate for some users|` +
		`\bsensitive content\b|\bage[- ]verified\b|\badult verification\b|\bolder than \d\d\b|\b\d\d years old\b|` +
		`\bunverified account cannot access nsfw`)

	// everyAccountText are the walls that every account passes, whatever it has
	// paid and whoever has invited it.
	everyAccountText = regexp.MustCompile(`login required to access this video|this video requires login|` +
		`login is required for this stream|login is required to access any iprima content|` +
		`account authentication is required|an account that has opted in is required|` +
		`requiring login for access to this content|nsfw tweet requires authentication|` +
		`may not be comfortable for some audiences|(?m:^\s*(?:error: )?please sign in\W*$)`)

	// registeredText is yt-dlp's stock phrase. Its extractors use it for every
	// kind of refusal: a free account, a subscription, a ticket, a private group.
	registeredText = regexp.MustCompile(`only available for registered users`)

	loginText = regexp.MustCompile(`login required|requires login|login is required|need to (?:log ?in|login)|` +
		`(?:must|have) (?:to )?be logged[- ]in|(?:must|have) (?:to )?be logged into|requires authentication|only works when logged-in`)

	// loginHint is what yt-dlp appends when an extractor asks for a login.
	loginHintText = regexp.MustCompile(`(?m)\.\s+use --(?:cookies|username)[^\n]*$`)
)

// freeAccountSites are the extractors that say "registered users" only when a
// free account is enough. It was read in the source of yt-dlp 2026.12.12.
func freeAccountSites() []string {
	return []string{
		"atresplayer", "play.tv", "laxarxames", "playsuisse", "vtm", "vrt", "vrtmax", "pr0gramm", "newgrounds",
	}
}

// cutLoginHint removes the advice to use cookies or a password. found reports
// that there was one, which means that the extractor asks for a login.
func cutLoginHint(text string) (reason string, found bool) {
	reason = loginHintText.ReplaceAllString(text, "")
	return reason, reason != text
}

// siteName returns the extractor of the first error line, such as "twitch" for
// "ERROR: [twitch:vod] 123: ...", or "".
func siteName(line string) string {
	match := sourceName.FindStringSubmatch(line)
	if match == nil {
		return ""
	}
	name, _, _ := strings.Cut(match[1], ":")
	return name
}

var sourceName = regexp.MustCompile(`^\s*error:\s*\[([^\]]+)\]`)
