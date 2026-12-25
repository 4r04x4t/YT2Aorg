package bot

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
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
		return aboutJob(job) + b.waitingText(lang, job.UserID, job)
	}
	if note := b.archiveWait(lang, job); note != "" {
		return note
	}
	key := string(job.State)
	if job.Kind == domain.JobLive && job.State == domain.JobDownloading {
		key = "recording"
	}
	name := botText(job.Identifier)
	if job.Identifier == "" {
		name = botURL(job.URL) // the user may want to open it
	}
	return b.t(lang, "bot.progress."+key, map[string]string{"name": name}) + b.recordingNote(lang, job) + b.queuedNote(lang, job)
}

// queuedNote says why a job is in the queue again although nothing keeps it from its turn,
// for example because the server was stopped.
func (b *Bot) queuedNote(lang string, job domain.Job) string {
	if job.State != domain.JobQueued || job.ErrorKind == "" {
		return ""
	}
	return "\n" + b.statusNote(lang, job.UserID, job)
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
		return b.t(lang, "bot.done", map[string]string{"url": botURL(app.ItemPage(job))}) +
			b.recordingNote(lang, job) + b.extrasResult(lang, job)
	case domain.JobCancelled:
		return strings.TrimSpace(b.t(lang, "bot.cancelled") + "\n" + b.statusNote(lang, job.UserID, job))
	case domain.JobSkipped, domain.JobBlocked, domain.JobNeedsSession:
		return aboutJob(job) + b.statusNote(lang, job.UserID, job)
	default:
		return aboutJob(job) + b.failedText(lang, job.UserID, job) + "\n" + b.t(lang, "bot.never")
	}
}

func (b *Bot) previewMessage(lang string, preview *app.Preview) ports.TelegramMessage {
	text := b.t(lang, "bot.preview", map[string]string{
		"title":       botText(preview.Title),
		"site":        botURL(preview.Site),
		"duration":    durationText(preview.Duration),
		"size":        humanBytes(preview.Size),
		"collection":  b.collectionText(lang, preview),
		"video_count": strconv.Itoa(preview.VideoCount),
		"streams":     b.t(lang, "bot.quality_"+string(preview.Options.Fetch.Mode())),
	})
	if preview.Links == 0 && len(preview.Entries) > 1 {
		text = b.t(lang, "bot.preview_many", map[string]string{
			"url":         botURL(preview.SourceURL),
			"site":        botURL(preview.Site),
			"first":       botText(firstNonempty(preview.Title, "-")),
			"collection":  b.collectionText(lang, preview),
			"video_count": strconv.Itoa(preview.VideoCount),
			"streams":     b.t(lang, "bot.quality_"+string(preview.Options.Fetch.Mode())),
		})
	}
	if preview.Links > 0 {
		text = b.t(lang, "bot.list_preview", map[string]string{
			"accepted":    strconv.Itoa(preview.LinksAccepted),
			"links":       strconv.Itoa(preview.Links),
			"size":        humanBytes(preview.Size),
			"collection":  b.collectionText(lang, preview),
			"video_count": strconv.Itoa(preview.VideoCount),
			"streams":     b.t(lang, "bot.quality_"+string(preview.Options.Fetch.Mode())),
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
func (b *Bot) previewNotes(lang string, preview *app.Preview) []string {
	var streams, ended, closed []app.VideoState
	for _, video := range preview.Videos {
		if video.Kind == domain.JobLive {
			streams = append(streams, video)
		}
		if video.JustEnded {
			ended = append(ended, video)
		}
		if video.Access != "" {
			closed = append(closed, video)
		}
	}
	var notes []string
	add := func(videos []app.VideoState, several string, single func(app.VideoState) string) {
		switch {
		case len(videos) == 0:
		case len(preview.Entries) > 1:
			notes = append(notes, b.bundle.N(lang, several, len(videos), nil))
		default:
			notes = append(notes, single(videos[0]))
		}
	}
	add(streams, "bot.preview_streams", func(video app.VideoState) string { return b.streamNote(lang, video) })
	add(ended, "bot.preview_ended", func(app.VideoState) string { return b.t(lang, "bot.preview_just_ended") })
	add(closed, "bot.preview_closed", func(video app.VideoState) string { return b.t(lang, "access.note."+video.Access) })
	for _, pause := range preview.Pauses {
		notes = append(notes, b.t(lang, "bot.preview_paused", map[string]string{
			"site": botURL(pause.Site), "time": b.timeLeft(lang, pause.Until),
		}))
	}
	return slices.Concat(notes, b.archivedNotes(lang, preview), b.broadcastNotes(lang, preview), b.extrasNotes(lang, preview))
}

// streamNote tells what archiving does with a live or scheduled stream.
func (b *Bot) streamNote(lang string, stream app.VideoState) string {
	switch {
	case stream.FromNow:
		return b.fromNowNote(lang, stream, "bot.preview_from_now")
	case !stream.Upcoming:
		return b.t(lang, "bot.preview_live")
	case stream.StartsAt.IsZero():
		return b.t(lang, "bot.preview_upcoming_unknown")
	default:
		return b.t(lang, "bot.preview_upcoming", map[string]string{"time": telegramTime(stream.StartsAt)})
	}
}
