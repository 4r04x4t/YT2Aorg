package bot

import (
	"context"
	"errors"
	"strconv"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Progress sends or throttles the editable progress message for a job. A job
// that went back to the queue gets a message that says why and until when.
func (b *Bot) Progress(ctx context.Context, job *domain.Job) error {
	if job.ChatID == 0 {
		return nil
	}
	now := b.now()
	b.mu.Lock()
	last := b.lastEdit[job.ID]
	throttled := job.MessageID != 0 && job.State != domain.JobQueued && now.Sub(last) < b.EditInterval
	b.mu.Unlock()
	if throttled {
		return nil
	}
	lang := b.language(b.users[job.UserID], "")
	message := ports.TelegramMessage{Text: b.progressText(lang, *job)}
	// A worker learns that its job was cancelled only after it reported progress.
	if stored, err := b.store.Get(ctx, job.ID); err == nil && stored.State == domain.JobCancelled {
		defer b.forgetProgress(job.ID)
		if job.MessageID == 0 {
			return nil
		}
		message.Text = b.t(lang, "bot.cancelled")
	}
	if err := b.sendOrEdit(ctx, job, message); err != nil {
		return err
	}
	b.mu.Lock()
	b.lastEdit[job.ID] = now
	b.mu.Unlock()
	return nil
}

func (b *Bot) progressText(lang string, job domain.Job) string {
	if b.waiting(job) {
		return b.waitingText(lang, job)
	}
	key := string(job.State)
	if job.Kind == domain.JobLive && job.State == domain.JobDownloading {
		key = "recording"
	}
	return b.t(lang, "bot.progress."+key,
		map[string]string{"name": botText(firstNonempty(job.Identifier, job.URL))})
}

// Complete implements ports.Notifier and ends the editable progress message
// with an archive.org link or a localized, secret-free outcome.
func (b *Bot) Complete(ctx context.Context, job *domain.Job) error {
	defer b.forgetProgress(job.ID)
	if job.ChatID == 0 {
		return nil
	}
	lang := b.language(b.users[job.UserID], "")
	text := b.completionText(lang, *job)
	return b.sendOrEdit(ctx, job, ports.TelegramMessage{
		Text: text, Buttons: b.retryButtons(lang, *job),
	})
}

func (b *Bot) sendOrEdit(ctx context.Context, job *domain.Job, message ports.TelegramMessage) error {
	message = telegramBoundedMessage(message)
	if job.MessageID != 0 {
		err := b.client.Edit(ctx, job.ChatID, job.MessageID, message)
		if !messageGone(err) {
			return err
		}
	}
	id, err := b.client.Send(ctx, job.ChatID, message)
	if err != nil {
		return err
	}
	job.MessageID = id
	return nil
}

// messageGone reports that an edit failed because the user deleted the message.
// Only then is a new message right: after another error, such as a timeout, the
// edit may still have been applied. The transport marks such an error with a
// MessageGone method.
func messageGone(err error) bool {
	var gone interface{ MessageGone() bool }
	return errors.As(err, &gone) && gone.MessageGone()
}

func (b *Bot) completionText(lang string, job domain.Job) string {
	switch job.State {
	case domain.JobDone:
		return b.t(lang, "bot.done", map[string]string{"url": botURL(itemPage(job))}) + b.extrasResult(lang, job)
	case domain.JobCancelled:
		return b.t(lang, "bot.cancelled")
	case domain.JobSkipped, domain.JobBlocked:
		return b.statusNote(lang, job)
	default:
		return b.failedText(lang, job)
	}
}

func (b *Bot) previewMessage(lang string, preview *telegramPreview) ports.TelegramMessage {
	text := b.t(lang, "bot.preview", map[string]string{
		"title":       botText(preview.Title),
		"site":        botURL(preview.Site),
		"duration":    durationText(preview.Duration),
		"size":        humanBytes(preview.Size),
		"collection":  b.collectionText(lang, preview),
		"video_count": strconv.Itoa(preview.VideoCount),
		"streams":     string(preview.Options.Fetch.Mode()),
	})
	if preview.Links > 0 {
		text = b.t(lang, "bot.list_preview", map[string]string{
			"accepted":    strconv.Itoa(preview.LinksAccepted),
			"links":       strconv.Itoa(preview.Links),
			"size":        humanBytes(preview.Size),
			"collection":  b.collectionText(lang, preview),
			"video_count": strconv.Itoa(preview.VideoCount),
			"streams":     string(preview.Options.Fetch.Mode()),
		})
	}
	for _, note := range b.previewNotes(lang, preview) {
		text += "\n\n" + note
	}
	return ports.TelegramMessage{
		Text: text,
		Buttons: [][]ports.TelegramButton{
			{{Text: b.t(lang, "bot.button_archive"), CallbackData: "archive:" + preview.Token}},
			{
				{Text: b.t(lang, "bot.button_quality"), CallbackData: "quality:" + preview.Token},
				{Text: b.t(lang, "bot.button_collection"), CallbackData: "collection:" + preview.Token},
			},
			{{Text: b.t(lang, "bot.button_cancel"), CallbackData: "cancel:" + preview.Token}},
		},
	}
}

// previewNotes tells what to know before archiving: what happens with streams,
// and that a job will stop. A preview of several videos counts them.
func (b *Bot) previewNotes(lang string, preview *telegramPreview) []string {
	var streams, ended, unpublished []videoState
	for _, video := range preview.Videos {
		if video.Kind == domain.JobLive {
			streams = append(streams, video)
		}
		if video.JustEnded {
			ended = append(ended, video)
		}
		if video.Warning != "" {
			unpublished = append(unpublished, video)
		}
	}
	var notes []string
	add := func(videos []videoState, several string, single func(videoState) string) {
		switch {
		case len(videos) == 0:
		case len(preview.Entries) > 1:
			notes = append(notes, b.bundle.N(lang, several, len(videos), nil))
		default:
			notes = append(notes, single(videos[0]))
		}
	}
	add(streams, "bot.preview_streams", func(video videoState) string { return b.streamNote(lang, video) })
	add(ended, "bot.preview_ended", func(videoState) string { return b.t(lang, "bot.preview_just_ended") })
	add(unpublished, "bot.preview_unpublished", func(video videoState) string { return b.t(lang, video.Warning) })
	return append(notes, b.extrasNotes(lang, preview)...)
}

// streamNote tells what archiving does with a live or scheduled stream.
func (b *Bot) streamNote(lang string, stream videoState) string {
	switch {
	case !stream.Upcoming:
		return b.t(lang, "bot.preview_live")
	case stream.StartsAt.IsZero():
		return b.t(lang, "bot.preview_upcoming_unknown")
	default:
		return b.t(lang, "bot.preview_upcoming", map[string]string{"time": telegramTime(stream.StartsAt)})
	}
}
