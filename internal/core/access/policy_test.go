package access

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	site    = "youtube.com"
	channel = "UCaaaaaaaaaaaaaaaaaaaaaa"
	other   = "UCbbbbbbbbbbbbbbbbbbbbbb"
	video   = "video000001"
)

var when = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

// every ruling and every kind of use, named for the messages of the tests.
var (
	rulings = map[string]Ruling{
		"no choice":           {},
		"skip":                {Mode: domain.MembersSkip},
		"keep-private":        {Mode: domain.MembersKeepPrivate},
		"publish":             {Mode: domain.MembersPublish, Confirmed: true},
		"publish unconfirmed": {Mode: domain.MembersPublish},
	}
	uses = map[string]Use{
		"anonymous": {}, "login": {Login: true}, "age": {Login: true, AgeVerified: true},
		"member": {Login: true, Member: true}, "everything": Everything(),
	}
)

func TestDecide(t *testing.T) {
	wait := func(need domain.SessionNeed) Decision { return Decision{Action: Wait, Need: need} }
	login, age := domain.SessionNeed{Channel: channel}, domain.SessionNeed{Channel: channel, AgeVerified: true}
	member := domain.SessionNeed{Channel: channel, Member: true}
	both := domain.SessionNeed{Channel: channel, Member: true, AgeVerified: true}
	publish, private, skip := Decision{Action: Publish}, Decision{Action: KeepPrivate}, Decision{Action: Skip}
	for _, tt := range []struct {
		availability string
		age          int
		use, ruling  string
		want         Decision
	}{
		// Open to everybody: archived, whether or not a login was used.
		{"public", 0, "anonymous", "no choice", publish},
		{"public", 0, "everything", "no choice", publish},
		{"public", 0, "everything", "skip", publish},
		{"public", 0, "member", "keep-private", publish},
		{"unlisted", 0, "anonymous", "no choice", publish},
		{"unlisted", 0, "everything", "no choice", publish},
		{"", 0, "anonymous", "no choice", publish},
		{"", 0, "everything", "no choice", publish},
		{"", 0, "anonymous", "keep-private", publish},
		// Age-restricted: only an account that may watch it.
		{"public", 17, "anonymous", "no choice", publish},
		{"public", 18, "anonymous", "no choice", wait(age)},
		{"public", 18, "login", "no choice", wait(age)},
		{"public", 18, "member", "no choice", wait(age)},
		{"public", 18, "age", "no choice", publish},
		{"unlisted", 21, "age", "no choice", publish},
		{"", 18, "anonymous", "no choice", wait(age)},
		{"", 18, "everything", "no choice", publish},
		// Only after a login.
		{"needs_auth", 0, "anonymous", "no choice", wait(login)},
		{"needs_auth", 0, "login", "no choice", publish},
		{"needs_auth", 0, "everything", "skip", publish},
		{"needs_auth", 18, "login", "no choice", wait(age)},
		{"needs_auth", 18, "age", "no choice", publish},
		// Not for everybody: the owner of the server chooses.
		{"subscriber_only", 0, "everything", "no choice", skip},
		{"subscriber_only", 0, "everything", "skip", skip},
		{"subscriber_only", 0, "anonymous", "skip", skip},
		{"subscriber_only", 0, "anonymous", "keep-private", wait(member)},
		{"subscriber_only", 0, "age", "keep-private", wait(member)},
		{"subscriber_only", 0, "member", "keep-private", private},
		{"subscriber_only", 0, "member", "publish", publish},
		{"subscriber_only", 0, "member", "publish unconfirmed", private},
		{"subscriber_only", 0, "anonymous", "publish", wait(member)},
		{"subscriber_only", 18, "member", "publish", wait(both)},
		{"subscriber_only", 18, "everything", "publish", publish},
		{"premium_only", 0, "everything", "no choice", skip},
		{"premium_only", 0, "member", "keep-private", private},
		{"premium_only", 0, "member", "publish", publish},
		{"private", 0, "everything", "no choice", skip},
		{"private", 0, "member", "keep-private", private},
		{"private", 0, "member", "publish", publish},
		{"private", 0, "login", "publish", wait(member)},
		// A value that nobody here knows is not a missing value.
		{"patrons_first", 0, "everything", "no choice", skip},
		{"patrons_first", 0, "everything", "keep-private", private},
	} {
		name := fmt.Sprintf("%s/%d/%s/%s", tt.availability, tt.age, tt.use, tt.ruling)
		t.Run(name, func(t *testing.T) {
			content := Content{Audience: AudienceOf(tt.availability), AgeLimit: tt.age, Site: site, Channel: channel}
			got := Decide(content, uses[tt.use], rulings[tt.ruling])
			got.Audience = tt.want.Audience
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// brokenRule says what is wrong with an answer of the policy, or returns "".
func brokenRule(content Content, use Use, ruling Ruling, got Action) string {
	closed, wentOut := content.Audience.Restricted(), got == Publish || got == KeepPrivate
	switch {
	case closed && got == Publish && !ruling.Confirmed:
		return "published without a confirmation"
	case closed && wentOut && !use.Member:
		return "archived without a session that has access"
	case !closed && got != Publish && got != Wait:
		return "left out, but it is open"
	case content.AgeLimit >= 18 && !use.AgeVerified && wentOut:
		return "archived without an age-verified session"
	}
	return ""
}

// TestNothingClosedIsPublishedUnconfirmed walks through every combination: what
// is not for everybody goes to archive.org only with a confirmation.
func TestNothingClosedIsPublishedUnconfirmed(t *testing.T) {
	for _, availability := range []string{"", "public", "unlisted", "needs_auth", "subscriber_only", "premium_only", "private", "new_kind"} {
		for _, age := range []int{0, 18} {
			for useName, use := range uses {
				for rulingName, ruling := range rulings {
					content := Content{Audience: AudienceOf(availability), AgeLimit: age, Site: site}
					got := Decide(content, use, ruling)
					if broken := brokenRule(content, use, ruling, got.Action); broken != "" {
						t.Errorf("%q age %d, %s, %s: %s: %s", availability, age, useName, rulingName, got.Action, broken)
					}
				}
			}
		}
	}
}

func TestAudienceNames(t *testing.T) {
	for _, name := range []string{"", "public", "unlisted", "needs_auth", "subscriber_only", "premium_only", "private"} {
		if got := AudienceOf(name).String(); got != name {
			t.Errorf("%q became %q", name, got)
		}
	}
	if Open.String() != "" || Open.Restricted() || Unclear.String() != "private" || !Unclear.Restricted() {
		t.Error("what this program found out itself must read as the site's silence, or as private")
	}
}

// TestDecideWhatIsUnclear: the login that reached such a video is good enough to
// keep it, but it is published only with a confirmation.
func TestDecideWhatIsUnclear(t *testing.T) {
	for _, tt := range []struct {
		age         int
		use, ruling string
		want        Action
	}{
		{0, "login", "no choice", Skip}, {0, "everything", "skip", Skip},
		{0, "login", "keep-private", KeepPrivate}, {0, "everything", "keep-private", KeepPrivate},
		{0, "login", "publish unconfirmed", KeepPrivate}, {0, "login", "publish", Publish},
		{18, "login", "keep-private", Wait}, {18, "age", "keep-private", KeepPrivate},
	} {
		got := Decide(Content{Audience: Unclear, AgeLimit: tt.age}, uses[tt.use], rulings[tt.ruling])
		if got.Action != tt.want || got.Need.Member {
			t.Errorf("age %d, %s, %s: got %+v, want %s", tt.age, tt.use, tt.ruling, got, tt.want)
		}
	}
	if err := (Decision{Action: Skip, Audience: Unclear}).Err(site); !errors.Is(err, domain.ErrAccessUnclear) {
		t.Errorf("Err() = %v", err)
	}
}

func TestDecisionErr(t *testing.T) {
	for _, tt := range []struct {
		name     string
		decision Decision
		want     []error
	}{
		{"publish", Decision{Action: Publish}, nil},
		{"keep private", Decision{Action: KeepPrivate, Audience: Members}, nil},
		{"members", Decision{Action: Skip, Audience: Members}, []error{domain.ErrMembersOnly}},
		{"premium", Decision{Action: Skip, Audience: Premium}, []error{domain.ErrMembersOnly}},
		{"private", Decision{Action: Skip, Audience: Private}, []error{domain.ErrPrivateContent, domain.ErrMembersOnly}},
		{"age", Decision{Action: Wait, Need: domain.SessionNeed{AgeVerified: true}}, []error{domain.ErrSessionNeeded, domain.ErrAgeRestricted}},
		{"login", Decision{Action: Wait}, []error{domain.ErrSessionNeeded, domain.ErrLoginRequired}},
		{"member", Decision{Action: Wait, Need: domain.SessionNeed{Member: true}}, []error{domain.ErrSessionNeeded, domain.ErrMembersOnly}},
		{"the zero value permits nothing", Decision{}, []error{domain.ErrMembersOnly}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.decision.Err(site)
			if (err == nil) != (tt.want == nil) {
				t.Fatalf("Err() = %v, want %v", err, tt.want)
			}
			for _, want := range tt.want {
				if !errors.Is(err, want) {
					t.Errorf("Err() = %v, want it to match %v", err, want)
				}
			}
		})
	}
}

func TestContentThen(t *testing.T) {
	first := Content{Audience: Members, AgeLimit: 18, Site: site, Channel: channel, Video: video}
	for _, tt := range []struct {
		name          string
		before, later Content
		want          Audience
	}{
		{"a later answer counts", first, Content{Audience: Public}, Public},
		{"it became closed", Content{Audience: Public}, Content{Audience: Members}, Members},
		{"no answer is not an opening", first, Content{Audience: Unstated}, Members},
		{"private stays private", Content{Audience: Private}, Content{}, Private},
		{"unlisted opens it, too", first, Content{Audience: Unlisted}, Unlisted},
		// niconico says needs_auth for videos that have to be paid for.
		{"a login wall opens nothing", first, Content{Audience: LoginOnly}, Members},
		{"nor does it open a private video", Content{Audience: Private}, Content{Audience: LoginOnly}, Private},
		{"another closed kind counts", first, Content{Audience: Premium}, Premium},
		{"a login wall after silence", Content{Audience: Open}, Content{Audience: LoginOnly}, LoginOnly},
		{"what was unclear becomes clear", Content{Audience: Unclear}, Content{Audience: LoginOnly}, LoginOnly},
		{"what was unclear stays unclear", Content{Audience: Unclear}, Content{}, Unclear},
		{"nothing known", Content{}, Content{}, Unstated},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.before.Then(tt.later); got.Audience != tt.want {
				t.Errorf("audience = %v, want %v", got.Audience, tt.want)
			}
		})
	}
	got := first.Then(Content{Audience: Members})
	if got.AgeLimit != 18 || got.Channel != channel || got.Video != video || got.Site != site {
		t.Errorf("a later answer without details lost them: %+v", got)
	}
}

func TestContentOf(t *testing.T) {
	info := domain.Info{ID: video, ChannelID: channel, Availability: "subscriber_only", AgeLimit: 18,
		WebpageURL: "https://www.youtube.com/watch?v=" + video}
	want := Content{Site: site, Video: video, Channel: channel, Audience: Members, AgeLimit: 18}
	if got := ContentOf("https://youtu.be/"+video, info); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if got := ContentOf("not a link", domain.Info{ID: video}); got.Site != "" {
		t.Errorf("site = %q for a link without one", got.Site)
	}
}

// TestChannelOfEverySite: a choice for a channel applies only when the metadata
// name the channel in the same way as ParseTarget.
func TestChannelOfEverySite(t *testing.T) {
	for _, tt := range []struct {
		name, target string
		info         domain.Info
		want         bool
	}{
		{"YouTube", channel, domain.Info{ChannelID: channel, UploaderID: "@name", WebpageURL: "https://www.youtube.com/watch?v=x"}, true},
		{"YouTube without a channel ID", channel, domain.Info{UploaderID: channel, WebpageURL: "https://www.youtube.com/watch?v=x"}, false},
		{"Twitch recording or stream", "twitch.tv/Some_Name", domain.Info{UploaderID: "some_name", WebpageURL: "https://www.twitch.tv/videos/1"}, true},
		{"Twitch channel by its link", "https://www.twitch.tv/some_name/videos?filter=archives&sort=time", domain.Info{UploaderID: "some_name", WebpageURL: "https://www.twitch.tv/videos/1"}, true},
		{"another Twitch channel", "twitch.tv/other", domain.Info{UploaderID: "some_name", WebpageURL: "https://www.twitch.tv/videos/1"}, false},
		{"another site with a channel ID", "vimeo.com/user1", domain.Info{ChannelID: "user1", WebpageURL: "https://vimeo.com/1"}, true},
		{"another site without one", "vimeo.com/user1", domain.Info{UploaderID: "user1", WebpageURL: "https://vimeo.com/1"}, false},
	} {
		target, err := ParseTarget(tt.target)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		rules := domain.MembersRules{Rules: []domain.MembersRule{{Site: target.Site, Channel: target.Channel, Mode: domain.MembersKeepPrivate}}}
		if got := RulingFor(rules, ContentOf("", tt.info)).Mode == domain.MembersKeepPrivate; got != tt.want {
			t.Errorf("%s: the choice for %+v applies: %t, want %t", tt.name, target, got, tt.want)
		}
	}
}

func TestContentOfError(t *testing.T) {
	for _, tt := range []struct {
		err     error
		refused bool
		want    Content
	}{
		{nil, false, Content{}},
		{errors.New("network is down"), false, Content{}},
		{domain.ErrBotCheck, false, Content{}},
		{domain.ErrUnavailable, false, Content{}},
		{fmt.Errorf("yt-dlp: %w", domain.ErrMembersOnly), true, Content{Audience: Members}},
		{domain.ErrAgeRestricted, true, Content{AgeLimit: 18}},
		{domain.ErrLoginRequired, true, Content{Audience: LoginOnly}},
		{domain.ErrPrivateContent, true, Content{Audience: Private}},
	} {
		got, refused := ContentOfError(tt.err)
		if got != tt.want || refused != tt.refused {
			t.Errorf("%v: got %+v, %t; want %+v, %t", tt.err, got, refused, tt.want, tt.refused)
		}
	}
}

func confirmed(scope domain.ConfirmationScope, target string) domain.Confirmation {
	return domain.Confirmation{ID: "proof-" + target, Scope: scope, Site: site, Target: target,
		Statement: "I own this content.", Language: "en", UserName: "admin", Interface: "cli", ConfirmedAt: when}
}

func TestRulingFor(t *testing.T) {
	rule := func(id string, mode domain.MembersMode) domain.MembersRule {
		r := domain.MembersRule{Site: site, Channel: id, Mode: mode}
		if id == "" {
			r.Site = ""
		}
		if mode == domain.MembersPublish {
			r.Confirmation = "proof-" + id
		}
		return r
	}
	at := func(changed time.Time, rule domain.MembersRule) domain.MembersRule {
		rule.ChangedAt = changed
		return rule
	}
	later := func(rule domain.MembersRule) domain.MembersRule { return at(when.Add(time.Minute), rule) }
	withdrawnVideo := confirmed(domain.ConfirmVideo, video)
	withdrawnVideo.WithdrawnAt = when.Add(time.Minute)
	proof := confirmed(domain.ConfirmChannel, channel)
	withdrawn := proof
	withdrawn.WithdrawnAt = when
	empty := proof
	empty.Statement = ""
	foreign := proof
	foreign.Site = "example.com"
	members := Content{Audience: Members, Site: site, Channel: channel, Video: video}
	unknown := members
	unknown.Channel = ""
	watched := unknown
	watched.Source = channel
	playlist := members
	playlist.Source = "site-123"
	for _, tt := range []struct {
		name    string
		content Content
		rules   []domain.MembersRule
		proofs  []domain.Confirmation
		want    Ruling
	}{
		{"nothing chosen", members, nil, nil, Ruling{Mode: domain.MembersSkip}},
		{"general choice", members, []domain.MembersRule{rule("", domain.MembersKeepPrivate)}, nil, Ruling{Mode: domain.MembersKeepPrivate}},
		{"the channel's choice beats the general one", members,
			[]domain.MembersRule{rule("", domain.MembersKeepPrivate), rule(channel, domain.MembersSkip)}, nil, Ruling{Mode: domain.MembersSkip}},
		{"another channel's choice", members, []domain.MembersRule{rule(other, domain.MembersKeepPrivate)}, nil, Ruling{Mode: domain.MembersSkip}},
		{"confirmed channel", members, []domain.MembersRule{rule(channel, domain.MembersPublish)}, []domain.Confirmation{proof},
			Ruling{Mode: domain.MembersPublish, Confirmed: true}},
		{"no confirmation", members, []domain.MembersRule{rule(channel, domain.MembersPublish)}, nil, Ruling{Mode: domain.MembersKeepPrivate}},
		{"withdrawn confirmation", members, []domain.MembersRule{rule(channel, domain.MembersPublish)}, []domain.Confirmation{withdrawn},
			Ruling{Mode: domain.MembersKeepPrivate}},
		{"confirmation without a text", members, []domain.MembersRule{rule(channel, domain.MembersPublish)}, []domain.Confirmation{empty},
			Ruling{Mode: domain.MembersKeepPrivate}},
		{"confirmation for the same ID on another site", members, []domain.MembersRule{rule(channel, domain.MembersPublish)},
			[]domain.Confirmation{foreign}, Ruling{Mode: domain.MembersKeepPrivate}},
		{"a general publish does not exist", members, []domain.MembersRule{rule("", domain.MembersPublish)}, []domain.Confirmation{proof},
			Ruling{Mode: domain.MembersKeepPrivate}},
		{"a confirmation alone changes nothing", members, nil, []domain.Confirmation{proof}, Ruling{Mode: domain.MembersSkip}},
		{"confirmed video", members, nil, []domain.Confirmation{confirmed(domain.ConfirmVideo, video)},
			Ruling{Mode: domain.MembersPublish, Confirmed: true}},
		{"confirmed video of a skipped channel", members, []domain.MembersRule{rule(channel, domain.MembersSkip)},
			[]domain.Confirmation{confirmed(domain.ConfirmVideo, video)}, Ruling{Mode: domain.MembersPublish, Confirmed: true}},
		{"video confirmed before its channel was set to skip", members, []domain.MembersRule{later(rule(channel, domain.MembersSkip))},
			[]domain.Confirmation{confirmed(domain.ConfirmVideo, video)}, Ruling{Mode: domain.MembersSkip}},
		{"video confirmed before its channel was set to keep-private", members, []domain.MembersRule{later(rule(channel, domain.MembersKeepPrivate))},
			[]domain.Confirmation{confirmed(domain.ConfirmVideo, video)}, Ruling{Mode: domain.MembersKeepPrivate}},
		{"video confirmed before its playlist was set to skip", playlist, []domain.MembersRule{later(rule("site-123", domain.MembersSkip))},
			[]domain.Confirmation{confirmed(domain.ConfirmVideo, video)}, Ruling{Mode: domain.MembersSkip}},
		{"video confirmed in the same moment", members, []domain.MembersRule{at(when, rule(channel, domain.MembersSkip))},
			[]domain.Confirmation{confirmed(domain.ConfirmVideo, video)}, Ruling{Mode: domain.MembersSkip}},
		{"the general choice is only for what has none of its own", members, []domain.MembersRule{later(rule("", domain.MembersSkip))},
			[]domain.Confirmation{confirmed(domain.ConfirmVideo, video)}, Ruling{Mode: domain.MembersPublish, Confirmed: true}},
		{"withdrawn confirmation of a video", members, nil, []domain.Confirmation{withdrawnVideo}, Ruling{Mode: domain.MembersSkip}},
		{"another video", members, nil, []domain.Confirmation{confirmed(domain.ConfirmVideo, "video000002")}, Ruling{Mode: domain.MembersSkip}},
		{"a channel ID is no video ID", members, nil, []domain.Confirmation{confirmed(domain.ConfirmVideo, channel)}, Ruling{Mode: domain.MembersSkip}},
		{"unknown channel in a watched one", watched, []domain.MembersRule{rule(channel, domain.MembersPublish)}, []domain.Confirmation{proof},
			Ruling{Mode: domain.MembersKeepPrivate}},
		{"playlist with a choice", playlist, []domain.MembersRule{rule("site-123", domain.MembersKeepPrivate)}, nil,
			Ruling{Mode: domain.MembersKeepPrivate}},
		{"playlist with a video of a confirmed channel", playlist,
			[]domain.MembersRule{rule("site-123", domain.MembersKeepPrivate), rule(channel, domain.MembersPublish)}, []domain.Confirmation{proof},
			Ruling{Mode: domain.MembersPublish, Confirmed: true}},
		{"unknown channel", unknown, []domain.MembersRule{rule(channel, domain.MembersPublish)}, []domain.Confirmation{proof},
			Ruling{Mode: domain.MembersSkip}},
		{"damaged choice", members, []domain.MembersRule{rule(channel, "everything")}, nil, Ruling{Mode: domain.MembersSkip}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := RulingFor(domain.MembersRules{Rules: tt.rules, Confirmations: tt.proofs}, tt.content)
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestMayMatter(t *testing.T) {
	unknown := Content{Audience: Members, Site: site, Video: video}
	known := unknown
	known.Channel = channel
	keep := domain.MembersRules{Rules: []domain.MembersRule{{Site: site, Channel: other, Mode: domain.MembersKeepPrivate}}}
	for _, tt := range []struct {
		name    string
		rules   domain.MembersRules
		content Content
		want    bool
	}{
		{"nothing chosen", domain.MembersRules{}, unknown, false},
		{"some channel of the site is wanted", keep, unknown, true},
		{"but not this one", keep, known, false},
		{"another site", keep, Content{Audience: Members, Site: "example.com"}, false},
		{"only refusals", domain.MembersRules{Rules: []domain.MembersRule{{Site: site, Channel: other, Mode: domain.MembersSkip}}}, unknown, false},
		{"general choice", domain.MembersRules{Rules: []domain.MembersRule{{Mode: domain.MembersKeepPrivate}}}, unknown, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := MayMatter(tt.rules, tt.content); got != tt.want {
				t.Errorf("got %t, want %t", got, tt.want)
			}
		})
	}
}

func TestErrorsNameNoSecrets(t *testing.T) {
	err := Decision{Action: Wait, Need: domain.SessionNeed{Member: true, Channel: channel}}.Err(site)
	if text := err.Error(); !strings.Contains(text, site) || !strings.Contains(text, "member") {
		t.Errorf("the error does not say what is needed: %s", text)
	}
}
