package bot

import (
	"strconv"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func applyTelegramCommentOption(options *domain.CommentOptions, key, raw string) error {
	if key == "comments" {
		options.Mode = domain.CommentMode(raw)
		return nil
	}
	limit, err := strconv.Atoi(raw)
	options.Limit = limit
	return err
}

func (b *Bot) extrasText(lang string) app.ExtrasText {
	return app.ExtrasText{Bundle: b.bundle, Lang: lang}
}

// extrasNotes says what will be archived next to the previewed videos. For one
// video that was looked up it is what the page really has, otherwise what the
// settings ask for.
func (b *Bot) extrasNotes(lang string, preview *telegramPreview) []string {
	kind := domain.JobLive
	for _, entry := range preview.Entries {
		if preview.Videos[entry.URL].Kind != domain.JobLive {
			kind = domain.JobVideo
		}
	}
	text := b.extrasText(lang).Settings(kind, preview.Options.Comments, preview.Options.Chat)
	if len(preview.Entries) == 1 {
		if video, known := preview.Videos[preview.Entries[0].URL]; known {
			text = b.extrasText(lang).Plan(video.Extras)
		}
	}
	if text == "" {
		return nil
	}
	return []string{b.t(lang, "bot.preview_extras", map[string]string{"extras": text})}
}

// extrasResult lists what was archived next to a video, and says when something
// is missing. The reason may hold details of the server, so it is not sent.
func (b *Bot) extrasResult(lang string, job domain.Job) string {
	text := ""
	if extras := b.extrasText(lang).Archived(job.Extras); extras != "" {
		text = "\n" + b.t(lang, "bot.done_extras", map[string]string{"extras": extras})
	}
	if job.ErrorKind == app.ExtrasIncompleteKind {
		text += "\n" + b.t(lang, "bot.done_extras_incomplete", problemArgs(job))
	}
	return text
}
