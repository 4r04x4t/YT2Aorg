package bot

import (
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func firstNonempty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func (b *Bot) formatTelegramJobs(lang string, viewer int64, jobs []domain.Job) string {
	lines := make([]string, len(jobs))
	for i, job := range jobs {
		lines[i] = b.formatTelegramJob(lang, viewer, job)
	}
	return strings.Join(lines, "\n\n")
}

func (b *Bot) formatTelegramJob(lang string, viewer int64, job domain.Job) string {
	text := b.t(lang, "bot.job_line", map[string]string{
		"state": b.stateText(lang, job),
		"id":    botText(job.ID),
		"url":   botURL(job.URL),
	})
	if note := b.statusNote(lang, viewer, job); note != "" {
		text += "\n" + note
	}
	if (job.State == domain.JobBlocked || job.State == domain.JobFailed) && job.ErrorKind != app.ArchiveSpamKind {
		text += "\n" + b.t(lang, "bot.retry_hint", map[string]string{"id": botText(job.ID)})
	}
	if page := app.ItemPage(job); job.State == domain.JobDone && page != "" {
		text += "\n" + b.t(lang, "bot.done", map[string]string{"url": botURL(page)}) +
			b.recordingNote(lang, job) + b.extrasResult(lang, job)
	}
	return text
}

func countTelegramJobs(stats domain.JobStats, states ...domain.JobState) string {
	var total int64
	for _, state := range states {
		total += stats.ByState[state]
	}
	return strconv.FormatInt(total, 10)
}

func botText(value string) string {
	value = sanitizeBotText(value)
	value = strings.Join(strings.Fields(value), " ")
	value = strings.NewReplacer(
		"@", "＠",
		"/", "／",
		".", "．",
	).Replace(value)
	return boundBotText(value)
}

func botURL(value string) string {
	return boundBotText(sanitizeBotText(value))
}

func sanitizeBotText(value string) string {
	return strings.Map(func(r rune) rune {
		if isBidiOrZeroWidth(r) {
			return -1
		}
		if unicode.IsControl(r) || (r >= 0x80 && r <= 0x9f) {
			return ' '
		}
		return r
	}, value)
}

func boundBotText(value string) string {
	runes := []rune(value)
	if len(runes) > maxTelegramTextRunes {
		return string(runes[:maxTelegramTextRunes])
	}
	return value
}

func isBidiOrZeroWidth(r rune) bool {
	switch {
	case r >= 0x200b && r <= 0x200f:
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2060 && r <= 0x206f:
		return true
	case r == 0x061c || r == 0xfeff:
		return true
	default:
		return false
	}
}

func telegramBoundedMessage(message ports.TelegramMessage) ports.TelegramMessage {
	text := telegramMessageText(message.Text)
	message.Text = text[:telegramPageEnd(text)]
	return message
}

// telegramTextPages splits a text into messages. A page ends between two
// paragraphs, else between two lines, and only cuts a line that is too long.
func telegramTextPages(value string) []string {
	value = telegramMessageText(value)
	var pages []string
	for {
		end := telegramPageEnd(value)
		if end == len(value) {
			return append(pages, value)
		}
		next := end
		for _, gap := range []string{"\n\n", "\n"} {
			// The gap may lie right behind the last character that fits.
			if cut := strings.LastIndex(value[:min(end+len(gap), len(value))], gap); cut > 0 {
				end, next = cut, cut+len(gap)
				break
			}
		}
		pages = append(pages, value[:end])
		if value = value[next:]; value == "" {
			return pages
		}
	}
}

// telegramPageEnd returns how many bytes of value fit one message.
func telegramPageEnd(value string) int {
	units := 0
	for i, r := range value {
		if units += utf16.RuneLen(r); units > maxTelegramMessageUTF16 {
			return i
		}
	}
	return len(value)
}

func telegramMessageText(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || !unicode.IsControl(r) && (r < 0x80 || r > 0x9f) {
			return r
		}
		return -1
	}, value)
}

func humanBytes(size int64) string {
	if size <= 0 {
		return "-"
	}
	// The same units and digits as on the page.
	units := []string{"B", "kB", "MB", "GB", "TB"}
	value, unit := float64(size), 0
	for value >= 999.5 && unit < len(units)-1 {
		value /= 1000
		unit++
	}
	digits := 1
	if unit == 0 || value >= 100 {
		digits = 0
	}
	return strings.TrimSuffix(strconv.FormatFloat(value, 'f', digits, 64), ".0") + " " + units[unit]
}

// durationText is "-" for streams and sites that tell no duration.
func durationText(duration time.Duration) string {
	if duration <= 0 {
		return "-"
	}
	return duration.Round(time.Second).String()
}

// collectionText shows what happens without a collection instead of nothing.
func (b *Bot) collectionText(lang string, preview *app.Preview) string {
	switch {
	case preview.Options.Collection != "":
		return botText(preview.Options.Collection)
	case len(preview.Entries) > 1:
		return b.t(lang, "bot.collection_missing")
	default:
		return b.t(lang, "bot.collection_default")
	}
}

var _ ports.Notifier = (*Bot)(nil)
