package bot

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// pauseAgain is how soon after the end of a pause a further bot check counts as
// its continuation.
const pauseAgain = time.Hour

// PauseLister tells which sites are paused now.
type PauseLister interface {
	SitePauses(ctx context.Context) ([]domain.SitePause, error)
}

// pauseMessage is the message that told a chat about a pause.
type pauseMessage struct {
	id    int64
	until time.Time
}

// pauseKey names a site in one chat.
func pauseKey(pause domain.QueuePause) string {
	return strconv.FormatInt(pause.ChatID, 10) + " " + pause.Site
}

// QueuePaused implements ports.PauseNotifier. A pause that became longer
// corrects its message; a new one is a new message, so that the user notices it.
func (b *Bot) QueuePaused(ctx context.Context, pause domain.QueuePause) error {
	if pause.ChatID == 0 {
		return nil
	}
	b.pauseMu.Lock()
	defer b.pauseMu.Unlock()
	key, now := pauseKey(pause), b.now()
	last := b.pauseMessages[key]
	lasts := last.id != 0 && last.until.After(now)
	begin := "bot.pause.begin"
	if last.id != 0 && !lasts && now.Sub(last.until) < pauseAgain {
		begin = "bot.pause.again"
	}
	lang := b.language(b.users[pause.UserID], "")
	message := telegramBoundedMessage(ports.TelegramMessage{Text: b.t(lang, begin, map[string]string{
		"site": botURL(pause.Site), "time": b.timeLeft(lang, pause.Until),
		"jobs": b.bundle.N(lang, "bot.pause.jobs", pause.Jobs, nil),
	}) + "\n\n" + b.t(lang, "bot.pause.advice", map[string]string{"site": botURL(pause.Site)})})
	if lasts {
		err := b.client.Edit(ctx, pause.ChatID, last.id, message)
		if err == nil {
			b.pauseMessages[key] = pauseMessage{id: last.id, until: pause.Until}
		}
		if !messageGone(err) {
			return err
		}
	}
	id, err := b.client.Send(ctx, pause.ChatID, message)
	if err != nil {
		return err
	}
	b.pauseMessages[key] = pauseMessage{id: id, until: pause.Until}
	return nil
}

// QueueResumed implements ports.PauseNotifier.
func (b *Bot) QueueResumed(ctx context.Context, pause domain.QueuePause) error {
	if pause.ChatID == 0 {
		return nil
	}
	b.pauseMu.Lock()
	delete(b.pauseMessages, pauseKey(pause))
	b.pauseMu.Unlock()
	lang := b.language(b.users[pause.UserID], "")
	return b.sendText(ctx, pause.ChatID, b.t(lang, "bot.pause.end", map[string]string{
		"site": botURL(pause.Site), "jobs": b.bundle.N(lang, "bot.pause.left", pause.Jobs, nil),
	}))
}

// timeLeft formats a time together with how long it is until then, because the
// user may live in another time zone than UTC.
func (b *Bot) timeLeft(lang string, at time.Time) string {
	minutes := max(int(at.Sub(b.now()).Round(time.Minute).Minutes()), 0)
	args := map[string]string{"time": telegramTime(at), "minutes": strconv.Itoa(minutes)}
	if minutes < 60 {
		return b.t(lang, "pause.time_minutes", args)
	}
	args["hours"], args["minutes"] = strconv.Itoa(minutes/60), strconv.Itoa(minutes%60)
	return b.t(lang, "pause.time_hours", args)
}

// pausesFor returns the current pauses of the sites of the links. They are only
// a remark, so an error leaves them out.
func (b *Bot) pausesFor(ctx context.Context, urls func() ([]string, error)) []domain.SitePause {
	if b.pauses == nil {
		return nil
	}
	pauses, err := b.pauses.SitePauses(ctx)
	if err != nil || len(pauses) == 0 {
		return nil
	}
	links, err := urls()
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(pauses, func(pause domain.SitePause) bool {
		return !slices.ContainsFunc(links, func(url string) bool { return app.SiteOf(url) == pause.Site })
	})
}

func (b *Bot) pauseNotes(lang string, pauses []domain.SitePause) []string {
	notes := make([]string, len(pauses))
	for i, pause := range pauses {
		notes[i] = b.t(lang, "bot.pause.queue", map[string]string{
			"site": botURL(pause.Site), "time": b.timeLeft(lang, pause.Until),
		})
	}
	return notes
}

// withPauses adds to the reply about new or retried jobs that their site is
// paused.
func (b *Bot) withPauses(ctx context.Context, lang, reply string, jobs ...domain.Job) string {
	pauses := b.pausesFor(ctx, func() ([]string, error) {
		urls := make([]string, len(jobs))
		for i, job := range jobs {
			urls[i] = job.URL
		}
		return urls, nil
	})
	return strings.Join(append([]string{reply}, b.pauseNotes(lang, pauses)...), "\n\n")
}
