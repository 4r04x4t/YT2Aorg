package bot

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

// UploadHoldView tells whether uploads to archive.org are held.
type UploadHoldView func(ctx context.Context) (app.UploadHoldState, error)

// uploadHoldNotes tells an administrator everything about a hold of the uploads, and
// everybody else that there is one. It is a remark, so an error leaves it out.
func (b *Bot) uploadHoldNotes(ctx context.Context, lang string, user User) []string {
	if b.uploads == nil {
		return nil
	}
	state, err := b.uploads(ctx)
	switch {
	case err != nil || state.Open():
		return nil
	case user.Role != RoleAdmin:
		return []string{b.t(lang, "bot.reason_uploads_held")}
	}
	return []string{b.holdText(lang, state)}
}

func (b *Bot) holdText(lang string, state app.UploadHoldState) string {
	return strings.Join(app.HoldLines(func(key string, args map[string]string) string {
		return b.t(lang, key, safeHoldArgs(args))
	}, humanBytes, state), "\n")
}

// safeHoldArgs cleans the values that come from outside.
func safeHoldArgs(args map[string]string) map[string]string {
	args["name"] = botURL(args["name"]) // it has to be copied into a command
	if answer, found := args["answer"]; found {
		args["answer"] = botText(answer)
	}
	return args
}

// UploadsHeld tells every administrator about a change of a hold.
func (b *Bot) UploadsHeld(ctx context.Context, news app.HoldNews, state app.UploadHoldState) error {
	var failed error
	for _, id := range b.admins() {
		lang := b.language(b.users[id], "")
		text := b.holdText(lang, state)
		args := safeHoldArgs(map[string]string{"name": state.Name(), "room": humanBytes(state.Room), "size": humanBytes(state.Bytes)})
		args["segments"] = strconv.Itoa(state.Segments)
		switch news {
		case app.HoldEnded:
			text = b.t(lang, "hold.ended", args)
		case app.HoldRoom:
			text = b.t(lang, "hold.room_back", args)
		}
		failed = errors.Join(failed, b.sendText(ctx, id, text))
	}
	return failed
}

// admins returns the user IDs of the administrators, which are also those of their chats
// with the bot.
func (b *Bot) admins() []int64 {
	var ids []int64
	for id, user := range b.users {
		if user.Role == RoleAdmin {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}
