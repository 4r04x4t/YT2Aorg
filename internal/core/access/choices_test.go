package access

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func members() (*Choices, *memoryRules) {
	store := &memoryRules{}
	return &Choices{Store: store, Now: func() time.Time { return when }}, store
}

func admin() Actor {
	return Actor{Owner: domain.OwnerOf(0), Admin: true, Name: "local administrator", Interface: "cli"}
}

func TestParseTarget(t *testing.T) {
	for raw, want := range map[string]Target{
		"all":   {},
		" ALL ": {},
		channel: {Site: site, Channel: channel},
		"https://www.youtube.com/channel/" + channel + "/videos": {Site: site, Channel: channel},
		"site-0123456789abcdef01234567":                          {Channel: "site-0123456789abcdef01234567"},
		"twitch.tv/12345":                                        {Site: "twitch.tv", Channel: "12345"},
		"https://www.twitch.tv/Name/videos?filter=archives":      {Site: "twitch.tv", Channel: "name"},
		"twitch-some_name":                                       {Site: "twitch.tv", Channel: "some_name"}, // its ID in the list of channels
		"https://vimeo.com/user1":                                {Site: "vimeo.com", Channel: "user1"},
	} {
		if got, err := ParseTarget(raw); err != nil || got != want {
			t.Errorf("%q: got %+v, %v; want %+v", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "@handle", "https://www.youtube.com/@handle", "UCshort", "twitch.tv/", "a b/c", "twitch.tv/a b", "nonsense", "twitch-", "twitch-a b",
		"https://www.twitch.tv/videos/1234567890", "https://vimeo.com/a/b"} {
		if got, err := ParseTarget(raw); err == nil {
			t.Errorf("%q was accepted as %+v", raw, got)
		}
	}
}

func TestChooseMode(t *testing.T) {
	target := Target{Site: site, Channel: channel}
	user := Actor{Owner: domain.OwnerOf(7), Name: "Telegram user 7", Interface: "bot"}
	for _, tt := range []struct {
		name   string
		actor  Actor
		target Target
		mode   domain.MembersMode
		err    error
	}{
		{"keep", admin(), target, domain.MembersKeepPrivate, nil},
		{"skip", admin(), target, domain.MembersSkip, nil},
		{"general", admin(), Target{}, domain.MembersKeepPrivate, nil},
		{"watched source", admin(), Target{Channel: "site-1"}, domain.MembersKeepPrivate, nil},
		{"not an administrator", user, target, domain.MembersKeepPrivate, ErrAdminOnly},
		{"nobody", Actor{Admin: true}, target, domain.MembersKeepPrivate, ErrAdminOnly},
		{"publish needs the confirmation", admin(), target, domain.MembersPublish, ErrConfirmationNeeded},
		{"nonsense", admin(), target, "maybe", ErrUnknownMode},
	} {
		t.Run(tt.name, func(t *testing.T) {
			choices, store := members()
			err := choices.Choose(t.Context(), tt.actor, tt.target, tt.mode)
			if !errors.Is(err, tt.err) || (err == nil) != (tt.err == nil) {
				t.Fatalf("err = %v, want %v", err, tt.err)
			}
			if stored := len(store.all.Rules) == 1; stored != (tt.err == nil) {
				t.Errorf("stored = %t", stored)
			}
		})
	}
}

func TestStatementNamesTheChannel(t *testing.T) {
	target := Target{Site: site, Channel: channel}
	choices, _ := members()
	english, hungarian := choices.Statement("en", target), choices.Statement("hu", target)
	if !strings.Contains(english, "I own this content or have the creator's permission") || !strings.Contains(english, channel) ||
		english == hungarian || !strings.Contains(hungarian, channel) {
		t.Fatalf("statements:\n%s\n%s", english, hungarian)
	}
}

func TestPublishNeedsTheExactStatement(t *testing.T) {
	target := Target{Site: site, Channel: channel}
	choices, store := members()
	english, hungarian := choices.Statement("en", target), choices.Statement("hu", target)
	other := choices.Statement("en", Target{Site: site, Channel: other})
	for name, text := range map[string]string{
		"empty": "", "yes": "yes", "another channel": other, "shortened": english[:20], "wrong language": hungarian,
	} {
		if _, err := choices.Publish(t.Context(), admin(), target, "en", text); !errors.Is(err, ErrStatement) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	for name, bad := range map[string]Target{"everything": {}, "a watched source": {Site: site, Channel: "site-1"}, "no site": {Channel: channel}} {
		if _, err := choices.Publish(t.Context(), admin(), bad, "en", choices.Statement("en", bad)); !errors.Is(err, ErrNotOneChannel) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	for name, actor := range map[string]Actor{
		"a user": {Owner: domain.OwnerOf(7), Name: "u"}, "nobody": {Admin: true, Name: "x"}, "no name": {Owner: domain.OwnerOf(0), Admin: true},
	} {
		if _, err := choices.Publish(t.Context(), actor, target, "en", english); !errors.Is(err, ErrAdminOnly) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if len(store.all.Rules)+len(store.all.Confirmations) != 0 {
		t.Fatal("a refused confirmation left something behind")
	}
}

func TestPublishRecordsTheConfirmation(t *testing.T) {
	target := Target{Site: site, Channel: channel}
	choices, store := members()
	english := choices.Statement("en", target)
	proof, err := choices.Publish(t.Context(), admin(), target, "en", english)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Confirmation{ID: proof.ID, Scope: domain.ConfirmChannel, Site: site, Target: channel, Statement: english, Language: "en",
		UserName: "local administrator", Interface: "cli", ConfirmedAt: when}
	if proof != want || proof.ID == "" || store.all.Confirmations[0] != want {
		t.Errorf("recorded %+v", proof)
	}
	content := Content{Audience: Members, Site: site, Channel: channel}
	if got := RulingFor(store.all, content); !got.Confirmed {
		t.Errorf("ruling = %+v", got)
	}
	if err := choices.Choose(t.Context(), admin(), target, domain.MembersKeepPrivate); err != nil {
		t.Fatal(err)
	}
	if got := RulingFor(store.all, content); got.Confirmed || len(store.all.Confirmations) != 1 || store.all.Confirmations[0].WithdrawnAt.IsZero() {
		t.Errorf("the confirmation was not withdrawn: %+v", got)
	}
}

func TestConfirmVideo(t *testing.T) {
	choices, store := members()
	target := Target{Site: site, Video: video, Title: "A \"film\"\nwith a line break"}
	text := choices.Statement("en", target)
	if !strings.Contains(text, video) || strings.Contains(text, "\n") {
		t.Errorf("statement = %q", text)
	}
	if _, err := choices.Publish(t.Context(), admin(), target, "en", text); err != nil {
		t.Fatal(err)
	}
	if len(store.all.Rules) != 0 || !store.all.Confirmations[0].Covers(domain.ConfirmVideo, site, video) {
		t.Errorf("stored %+v", store.all)
	}
	store.fail = errStore
	if _, err := choices.Publish(t.Context(), admin(), target, "en", text); !errors.Is(err, errStore) {
		t.Errorf("err = %v", err)
	}
}

func TestWithdraw(t *testing.T) {
	choices, store := members()
	for _, target := range []Target{{Site: site, Video: video}, {Site: site, Channel: channel}} {
		proof, err := choices.Publish(t.Context(), admin(), target, "en", choices.Statement("en", target))
		if err != nil {
			t.Fatal(err)
		}
		content := Content{Audience: Members, Site: site, Channel: target.Channel, Video: target.Video}
		if !RulingFor(store.all, content).Confirmed {
			t.Fatalf("%+v is not confirmed", target)
		}
		if _, err := choices.Withdraw(t.Context(), Actor{Owner: domain.OwnerOf(7), Name: "u"}, proof.ID); !errors.Is(err, ErrAdminOnly) {
			t.Errorf("by a user: %v", err)
		}
		if got, err := choices.Withdraw(t.Context(), admin(), proof.ID); err != nil || got.Target != proof.Target || got.WithdrawnAt.IsZero() {
			t.Errorf("withdrew %+v, %v", got, err)
		}
		if got := RulingFor(store.all, content); got.Confirmed || got.Mode == domain.MembersPublish {
			t.Errorf("%+v is still published: %+v", target, got)
		}
		if _, err := choices.Withdraw(t.Context(), admin(), proof.ID); !errors.Is(err, domain.ErrConfirmationNotFound) {
			t.Errorf("a second time: %v", err)
		}
	}
}
