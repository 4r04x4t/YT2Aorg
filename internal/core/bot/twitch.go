package bot

import (
	"context"
	"strconv"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

// broadcastNotes tells what the site does with the videos of a preview: which
// stream still runs, and when the oldest video is deleted.
func (b *Bot) broadcastNotes(lang string, preview *app.Preview) []string {
	var notes []string
	awaited := 0
	for _, video := range preview.Videos {
		if video.AwaitsEnd {
			awaited++
		}
		if video.FromNow && len(preview.Entries) > 1 {
			notes = append(notes, b.fromNowNote(lang, video, "bot.preview_from_now_several"))
		}
	}
	switch {
	case awaited > 0 && len(preview.Entries) > 1:
		notes = append(notes, b.bundle.N(lang, "bot.preview_kept_several", awaited, nil))
	case awaited > 0:
		notes = append(notes, b.t(lang, "bot.preview_kept"))
	}
	if note := b.deletionNote(lang, preview); note != "" {
		notes = append(notes, note)
	}
	if preview.NobodyKeeps(preview.Options.Collection) {
		notes = append(notes, b.t(lang, "bot.preview_test_collection"))
	}
	return notes
}

// deletionNote says when the site deletes the oldest past broadcast of a preview that is
// not archived yet.
func (b *Bot) deletionNote(lang string, preview *app.Preview) string {
	oldest, deletion := preview.Deletion(b.now())
	key := "bot.preview_expiring_between"
	switch {
	case deletion.Latest.IsZero():
		return ""
	case deletion.Earliest.Equal(deletion.Latest):
		key = "bot.preview_expiring_on"
	}
	return b.t(lang, key, map[string]string{
		"started": telegramDate(oldest), "earliest": telegramDate(deletion.Earliest), "latest": telegramDate(deletion.Latest),
	})
}

// fromNowNote tells that only the rest of a running stream can be recorded.
func (b *Bot) fromNowNote(lang string, stream app.VideoState, key string) string {
	if stream.Began.IsZero() {
		return b.t(lang, key)
	}
	return b.t(lang, key+"_since", map[string]string{"time": telegramTime(stream.Began)})
}

// directStream reports a job that records a stream of which Twitch keeps nothing.
func directStream(job domain.Job) bool {
	target, _ := links.Twitch(job.URL)
	return target.Kind == links.TwitchStream
}

// aboutJob begins a message that arrives on its own, perhaps hours later: it says
// which video it is about.
func aboutJob(job domain.Job) string {
	about := botURL(job.URL) + "\n"
	if title := botText(job.Options.Title); title != "" {
		about = title + "\n" + about
	}
	return about
}

// twitchStates describes the state of a watched Twitch channel.
func (b *Bot) twitchStates(lang string, videos app.ChannelVideoStates) []string {
	var notes []string
	if videos.OverLimit > 0 {
		notes = append(notes, b.t(lang, "bot.channel_over_limit", map[string]string{"count": strconv.Itoa(videos.OverLimit)}))
	}
	if !videos.NextDeletion.IsZero() {
		key := "bot.channel_deletes_between"
		if videos.NextDeletionFrom.Equal(videos.NextDeletion) {
			key = "bot.channel_deletes_on"
		}
		notes = append(notes, b.t(lang, key, map[string]string{
			"earliest": telegramDate(videos.NextDeletionFrom), "latest": telegramDate(videos.NextDeletion),
		}))
	}
	if note := b.troubleText(lang, videos.Health); note != "" {
		notes = append(notes, note)
	}
	return notes
}

func (b *Bot) troubleText(lang string, health app.ChannelHealth) string {
	if health.Trouble == "" {
		return ""
	}
	return b.t(lang, "bot.channel_trouble_"+string(health.Trouble), map[string]string{
		"count": strconv.Itoa(health.Failures), "since": telegramTime(health.Since),
	})
}

// ChannelTrouble tells the user who added a channel that its checks fail again and
// again. Nobody would notice otherwise that nothing of it is archived.
func (b *Bot) ChannelTrouble(ctx context.Context, channel domain.Channel, health app.ChannelHealth) error {
	if channel.ChatID == 0 {
		return nil
	}
	lang := b.language(b.users[channel.UserID], "")
	return b.sendText(ctx, channel.ChatID, b.t(lang, "bot.channel_trouble", map[string]string{"id": botText(channel.ID)})+
		"\n"+b.troubleText(lang, health))
}

// recordingNote says that a recording lacks the beginning of its stream, for a
// stream of which nobody has the beginning.
func (b *Bot) recordingNote(lang string, job domain.Job) string {
	target, _ := links.Twitch(job.URL)
	if target.Kind != links.TwitchStream || job.FirstCapturedAt.IsZero() || job.LiveFromStart {
		return ""
	}
	return "\n" + b.t(lang, "bot.live_from_now", map[string]string{"time": telegramTime(job.FirstCapturedAt)})
}

func fromTwitch(address string) bool {
	_, ok := links.Twitch(address)
	return ok
}

// telegramDate formats a day that is known only roughly.
func telegramDate(at time.Time) string { return at.UTC().Format(time.DateOnly) }

// twitchChannelNotes tells what to know about the settings of a watched channel.
func (b *Bot) twitchChannelNotes(lang string, channel domain.Channel) []string {
	var notes []string
	if app.ChannelVanishes(channel) {
		notes = append(notes, b.t(lang, "bot.preview_test_collection"))
	}
	if app.SkipsStreams(channel) {
		notes = append(notes, b.t(lang, "bot.channel_skips_streams"))
	}
	return notes
}
