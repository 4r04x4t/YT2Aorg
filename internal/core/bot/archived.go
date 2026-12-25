package bot

import (
	"context"
	"strconv"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// sendCutOff shows a job that archived only a part of its video, with its Retry button:
// this job can add the rest, and a new one could not.
func (b *Bot) sendCutOff(ctx context.Context, chatID int64, lang string, job domain.Job) error {
	_, err := b.client.Send(ctx, chatID, telegramBoundedMessage(ports.TelegramMessage{
		Text:    b.t(lang, "bot.part_archived") + "\n\n" + b.formatTelegramJob(lang, job.UserID, job),
		Buttons: b.retryButtons(lang, job),
	}))
	return err
}

// archivedText says that nothing is left to do for a link.
func (b *Bot) archivedText(lang string, archived app.ArchivedEntries, total int) string {
	if total == 1 {
		for _, page := range archived.Pages {
			return b.t(lang, "bot.already_archived", map[string]string{"url": botURL(page)})
		}
	}
	return b.t(lang, "bot.all_archived", map[string]string{"count": strconv.Itoa(total)})
}

// archivedNotes tells how many of the previewed videos will be skipped.
func (b *Bot) archivedNotes(lang string, preview *app.Preview) []string {
	var notes []string
	if count := len(preview.Archived.Pages); count > 0 {
		notes = append(notes, b.bundle.N(lang, "bot.preview_archived", count, map[string]string{"total": strconv.Itoa(len(preview.Entries))}))
	}
	if preview.Archived.Partly {
		notes = append(notes, b.t(lang, "bot.preview_archived_partly"))
	}
	if preview.Archived.Stopped {
		notes = append(notes, b.t(lang, "bot.preview_archived_stopped"))
	}
	return notes
}
