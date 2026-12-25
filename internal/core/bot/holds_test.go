package bot

import (
	"context"
	"errors"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func heldState() app.UploadHoldState {
	return app.UploadHoldState{UploadHold: domain.UploadHold{Item: "youtube-refused", Message: "HTTP 503 (appears to be spam)"},
		Streams: 2, Segments: 5, Bytes: 3_000_000_000, RoomKnown: true, Room: 1_000_000_000}
}

// /queue names the refused upload and the commands for an administrator. Everybody else
// learns why nothing goes on, and not whose upload it was.
func TestQueueShowsAHoldOfTheUploads(t *testing.T) {
	t.Parallel()
	for lang, want := range map[string][]string{
		"en": {"Nothing is sent to archive.org now", "youtube-refused", "appears to be spam", "on the disk: 5, together 3 GB", "room for 1 GB more", "yt2aorg jobs retry youtube-refused"},
		"hu": {"semmit sem küld az archive.org-ra", "youtube-refused", "appears to be spam", "száma: 5, összesen 3 GB", "Még ennyi fér el: 1 GB", "yt2aorg jobs retry youtube-refused"},
	} {
		c := newChannelChat(t, func(options *Options) {
			options.Users = []User{{ID: 1, Role: RoleAdmin, Language: lang}, {ID: 2, Role: RoleUser, Language: lang}}
			options.Uploads = func(context.Context) (app.UploadHoldState, error) { return heldState(), nil }
		})
		answer := c.say(1, "/queue")
		wantAnswer(t, answer, want...)
		checkRendered(t, answer)
		rejectText(t, c.say(2, "/queue"), "youtube-refused")
		wantAnswer(t, c.say(2, "/queue"), map[string]string{"en": "spam check refused another upload", "hu": "spamszűrője elutasított egy másik feltöltést"}[lang])
	}
	c := newChannelChat(t, func(options *Options) {
		options.Uploads = func(context.Context) (app.UploadHoldState, error) { return app.UploadHoldState{}, errors.New("locked") }
	})
	rejectText(t, c.say(1, "/queue"), "archive.org")
}

// Every administrator gets the news, in the own language, and nobody else.
func TestAdministratorsAreToldAboutAHold(t *testing.T) {
	t.Parallel()
	low, full := heldState(), heldState()
	low.Low = true
	full.Low, full.Full, full.Room = true, true, 0
	for _, tt := range []struct {
		news   app.HoldNews
		state  app.UploadHoldState
		en, hu string
	}{
		{app.HoldBegan, heldState(), "Nothing is sent to archive.org now", "semmit sem küld"},
		{app.HoldLow, low, "Warning: the room for recordings runs out, only 1 GB", "Figyelem: fogy a hely"},
		{app.HoldFull, full, "The room for recordings is used up", "Elfogyott a hely"},
		{app.HoldRoom, heldState(), "enough room for recordings again: 1 GB", "Újra van elég hely"},
		{app.HoldEnded, heldState(), "Uploads to archive.org go on", "folytatódik"},
	} {
		bot, client, _ := newTestBot(t)
		bot.users = map[int64]User{1: {ID: 1, Role: RoleAdmin, Language: "en"}, 2: {ID: 2, Role: RoleUser}, 3: {ID: 3, Role: RoleAdmin, Language: "hu"}}
		if err := bot.UploadsHeld(t.Context(), tt.news, tt.state); err != nil {
			t.Fatal(err)
		}
		sent := client.sent
		if len(sent) != 2 || sent[0].chatID != 1 || sent[1].chatID != 3 {
			t.Fatalf("%s: sent %+v", tt.news, sent)
		}
		wantText(t, sent[0].message.Text, tt.en)
		wantText(t, sent[1].message.Text, tt.hu)
		checkRendered(t, sent[0].message.Text)
		checkRendered(t, sent[1].message.Text)
		client.sendErr = errors.New("blocked by the user")
		if err := bot.UploadsHeld(t.Context(), tt.news, tt.state); err == nil {
			t.Error("a failure is not reported")
		}
	}
}
