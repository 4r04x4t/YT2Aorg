package bot

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// messageDeleter is implemented by a client that can remove a message.
type messageDeleter interface {
	Delete(ctx context.Context, chatID, messageID int64) error
}

// commandSessions manages the login sessions of the user who writes. Not even an
// administrator reaches those of somebody else.
func (b *Bot) commandSessions(ctx context.Context, user User, update ports.TelegramUpdate, lang string, parts []string) error {
	if b.logins == nil {
		text := b.t(lang, "bot.sessions_off")
		if update.Document != nil {
			text += "\n\n" + b.deleteMessage(ctx, update, lang)
		}
		return b.sendText(ctx, update.ChatID, text)
	}
	action := ""
	if len(parts) > 1 {
		action = strings.ToLower(parts[1])
	}
	owner, name := domain.OwnerOf(user.ID), strings.Join(parts[min(2, len(parts)):], " ")
	var (
		text string
		err  error
	)
	switch {
	case update.Document != nil:
		return b.addSession(ctx, user, update, lang, parts)
	case action == "add":
		text = b.t(lang, "bot.sessions_need_file")
	case action == "remove" && name != "":
		var removed domain.Session
		removed, err = b.logins.Remove(ctx, owner, name)
		text = b.t(lang, "bot.sessions_removed", sessionArgs(removed))
	case action == "check" && name != "":
		var session domain.Session
		session, _, err = b.logins.Check(ctx, owner, name)
		args := sessionArgs(session)
		args["state"] = b.sessionState(lang, session)
		text = b.t(lang, "bot.sessions_checked", args)
	default:
		text, err = b.sessionList(ctx, lang, owner)
	}
	return b.sessionReply(ctx, update.ChatID, lang, text, err)
}

// sessionReply sends text, or what went wrong.
func (b *Bot) sessionReply(ctx context.Context, chatID int64, lang, text string, err error) error {
	if err != nil {
		key, args := access.Message(err)
		if key == "" {
			return err
		}
		text = b.t(lang, key, args)
	}
	return b.sendText(ctx, chatID, text)
}

func sessionArgs(session domain.Session) map[string]string {
	return map[string]string{"name": botText(session.Name), "site": session.Site}
}

func (b *Bot) sessionState(lang string, session domain.Session) string {
	return b.t(lang, "access.state."+access.StateOf(session, b.now()), map[string]string{"time": telegramTime(session.Health.RestUntil)})
}

func (b *Bot) sessionList(ctx context.Context, lang string, owner domain.Owner) (string, error) {
	sessions, err := b.logins.List(ctx, owner)
	if err != nil {
		return "", err
	}
	var paragraphs []string
	for _, session := range sessions {
		args := sessionArgs(session)
		args["flags"], args["state"] = b.sessionFlags(lang, session), b.sessionState(lang, session)
		line := b.t(lang, "bot.sessions_line", args)
		if !session.ExpiresAt.IsZero() {
			line += ", " + b.t(lang, "bot.sessions_ends", map[string]string{"time": session.ExpiresAt.UTC().Format(time.DateOnly)})
		}
		paragraphs = append(paragraphs, line)
	}
	paragraphs = append(paragraphs, b.t(lang, "bot.sessions_help",
		map[string]string{"warning": b.t(lang, "access.account_warning")}))
	return strings.Join(paragraphs, "\n\n"), nil
}

func (b *Bot) sessionFlags(lang string, session domain.Session) string {
	var flags []string
	if session.AgeVerified {
		flags = append(flags, b.t(lang, "access.flag.age"))
	}
	if session.Member {
		flags = append(flags, b.t(lang, "access.flag.member"))
	}
	if len(session.Channels) > 0 {
		flags = append(flags, b.t(lang, "access.flag.channels", map[string]string{"ids": strings.Join(session.Channels, " ")}))
	}
	if len(flags) == 0 {
		return b.t(lang, "bot.sessions_any")
	}
	return strings.Join(flags, ", ")
}

// addSession saves the login in the file that came with the command. The message
// with the file is deleted in any case: it holds a login even when that could
// not be used.
func (b *Bot) addSession(ctx context.Context, user User, update ports.TelegramUpdate, lang string, parts []string) error {
	input, ok := sessionCaption(parts)
	switch document := update.Document; {
	case !ok || !strings.EqualFold(filepath.Ext(document.Name), ".txt"):
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.sessions_need_file")+"\n\n"+b.deleteMessage(ctx, update, lang))
	case document.Size > maxTelegramDocumentBytes:
		return b.sessionStored(ctx, update, lang, access.Added{}, &access.CookieError{Code: "too_large"})
	}
	cookies, err := b.client.Download(ctx, update.Document.ID)
	if err != nil {
		return b.sessionStored(ctx, update, lang, access.Added{}, err)
	}
	input.Cookies = cookies
	added, err := b.logins.Add(ctx, domain.OwnerOf(user.ID), input)
	return b.sessionStored(ctx, update, lang, added, err)
}

// sessionStored deletes the message with the login and tells what happened. An
// unexpected error is returned, so that it is answered and logged as usual.
func (b *Bot) sessionStored(ctx context.Context, update ports.TelegramUpdate, lang string, added access.Added, err error) error {
	note := b.deleteMessage(ctx, update, lang)
	if added.Session.ID != "" {
		note = b.addedText(lang, added) + "\n\n" + note
	}
	key, args := access.Message(err)
	if key != "" {
		return b.sendText(ctx, update.ChatID, b.t(lang, key, args)+"\n\n"+note)
	}
	return errors.Join(b.sendText(ctx, update.ChatID, note), err)
}

func (b *Bot) addedText(lang string, added access.Added) string {
	key := "bot.sessions_added"
	if added.Replaced {
		key = "bot.sessions_renewed"
	}
	lines := []string{b.t(lang, key, sessionArgs(added.Session))}
	if ends := added.Session.ExpiresAt; ends.IsZero() {
		lines = append(lines, b.t(lang, "access.no_expiry"))
	} else {
		lines = append(lines, b.t(lang, "access.expiry", map[string]string{"time": ends.UTC().Format(time.DateOnly)}))
	}
	if kept := added.Kept; kept.AgeVerified || kept.Member || len(kept.Channels) > 0 {
		args := sessionArgs(added.Session)
		args["flags"] = b.sessionFlags(lang, kept)
		lines = append(lines, b.t(lang, "bot.sessions_kept", args))
	}
	for _, counted := range []struct {
		key   string
		count int
	}{{"access.foreign", added.Foreign}, {"access.woken", added.Woken}} {
		if counted.count > 0 {
			lines = append(lines, b.t(lang, counted.key, map[string]string{"count": strconv.Itoa(counted.count)}))
		}
	}
	return strings.Join(append(lines, "", b.t(lang, "access.account_warning")), "\n")
}

// sessionCaption reads "/sessions add youtube.com age member UC... name=second".
func sessionCaption(parts []string) (input access.NewSession, ok bool) {
	if len(parts) < 3 || !strings.EqualFold(parts[1], "add") {
		return access.NewSession{}, false
	}
	input.Site = parts[2]
	for _, word := range parts[3:] {
		name, isName := strings.CutPrefix(word, "name=")
		switch {
		case isName:
			input.Name = name
		case strings.EqualFold(word, "age"):
			input.AgeVerified = true
		case strings.EqualFold(word, "member"):
			input.Member = true
		default:
			input.Channels = append(input.Channels, word)
		}
	}
	return input, true
}

// strayLogin answers a login that came without the command: as a file with
// another caption, or as text. It must not stay in the chat, and its lines are no
// links.
func (b *Bot) strayLogin(ctx context.Context, update ports.TelegramUpdate, lang string) error {
	return b.sendText(ctx, update.ChatID, b.t(lang, "bot.sessions_stray")+" "+b.t(lang, "bot.sessions_how")+
		"\n\n"+b.deleteMessage(ctx, update, lang))
}

// deleteMessage removes the message with a login from the chat and returns what
// the user has to know about it.
func (b *Bot) deleteMessage(ctx context.Context, update ports.TelegramUpdate, lang string) string {
	client, ok := b.client.(messageDeleter)
	if ok && update.MessageID != 0 && client.Delete(ctx, update.ChatID, int64(update.MessageID)) == nil {
		return b.t(lang, "bot.sessions_message_gone")
	}
	return b.t(lang, "bot.sessions_message_stays")
}
