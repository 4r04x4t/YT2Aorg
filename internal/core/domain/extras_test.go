package domain_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestCommentOptionsFillWhatIsNotSet(t *testing.T) {
	server := domain.CommentOptions{Mode: domain.CommentsAll, Limit: 700}
	tests := map[string]struct {
		channel, want domain.CommentOptions
	}{
		"nothing set": {domain.CommentOptions{},
			domain.CommentOptions{Mode: domain.CommentsAll, Limit: 700, MaxBytes: domain.DefaultCommentBytes}},
		"own mode keeps the server's limit": {domain.CommentOptions{Mode: domain.CommentsTop},
			domain.CommentOptions{Mode: domain.CommentsTop, Limit: 700, MaxBytes: domain.DefaultCommentBytes}},
		"off stays off": {domain.CommentOptions{Mode: domain.CommentsOff, Limit: 5},
			domain.CommentOptions{Mode: domain.CommentsOff, Limit: 5, MaxBytes: domain.DefaultCommentBytes}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := test.channel.Or(server).WithDefaults(); got != test.want {
				t.Fatalf("got %+v, want %+v", got, test.want)
			}
		})
	}
	for mode, want := range map[domain.CommentMode]int{
		domain.CommentsTop: domain.DefaultTopComments, domain.CommentsAll: domain.DefaultAllComments,
	} {
		if got := (domain.CommentOptions{Mode: mode}).WithDefaults().Limit; got != want {
			t.Errorf("default limit of %s = %d, want %d", mode, got, want)
		}
	}
}

func TestExtrasSettingsAreValidated(t *testing.T) {
	for _, o := range []domain.CommentOptions{
		{}, {Mode: domain.CommentsOff}, {Mode: domain.CommentsTop, Limit: 1},
		{Mode: domain.CommentsAll, Limit: domain.MaxComments, MaxBytes: domain.MaxCommentBytes},
	} {
		if err := o.Validate(); err != nil {
			t.Errorf("%+v: %v", o, err)
		}
	}
	for _, o := range []domain.CommentOptions{
		{Mode: "some"}, {Limit: -1}, {Limit: domain.MaxComments + 1}, {MaxBytes: -1}, {MaxBytes: domain.MaxCommentBytes + 1},
	} {
		if err := o.Validate(); !errors.Is(err, domain.ErrInvalidExtras) {
			t.Errorf("%+v: error = %v", o, err)
		}
	}
	for mode, valid := range map[domain.ChatMode]bool{
		"": true, domain.ChatOff: true, domain.ChatMessages: true, domain.ChatMessagesAndAvatars: true, "on": false,
	} {
		if err := mode.Validate(); (err == nil) != valid {
			t.Errorf("chat %q: %v", mode, err)
		}
	}
	if domain.ChatMode("").Or(domain.ChatMessages) != domain.ChatMessages || domain.ChatOff.Or(domain.ChatMessages) != domain.ChatOff {
		t.Error("only an unset chat mode follows the fallback")
	}
	if domain.ChatOff.Enabled() || domain.ChatMode("").Enabled() || !domain.ChatMessages.Enabled() {
		t.Error("Enabled is wrong")
	}
}

// Jobs and channels stored before comments existed must stay byte for byte what
// they were, so that an older version can still read them.
func TestUnsetExtrasAreNotStored(t *testing.T) {
	for _, value := range []any{domain.JobOptions{}, domain.ChannelOptions{}} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(data); got != "{}" && got != `{"fetch":{}}` {
			t.Errorf("%T = %s", value, got)
		}
	}
	var options domain.JobOptions
	if err := json.Unmarshal([]byte(`{"chat":"messages","comments":{"mode":"top","limit":9}}`), &options); err != nil {
		t.Fatal(err)
	}
	if options.Comments != (domain.CommentOptions{Mode: domain.CommentsTop, Limit: 9}) || options.Chat != domain.ChatMessages {
		t.Fatalf("options = %+v", options)
	}
}
