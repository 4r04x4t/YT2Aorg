package bot

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func firstURL(entries []ports.Entry, fallback string) string {
	for _, entry := range entries {
		if entry.URL != "" {
			return entry.URL
		}
	}
	return fallback
}

func firstNonempty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func telegramSite(raw, fallback string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return fallback
}

func (b *Bot) formatTelegramJobs(lang string, jobs []domain.Job) string {
	lines := make([]string, len(jobs))
	for i, job := range jobs {
		lines[i] = b.formatTelegramJob(lang, job)
	}
	return strings.Join(lines, "\n\n")
}

func (b *Bot) formatTelegramJob(lang string, job domain.Job) string {
	text := b.t(lang, "bot.job_line", map[string]string{
		"state": b.stateText(lang, job),
		"id":    botText(job.ID),
		"url":   botURL(job.URL),
	})
	if note := b.statusNote(lang, job); note != "" {
		text += "\n" + note
	}
	if job.State == domain.JobBlocked || job.State == domain.JobFailed {
		text += "\n" + b.t(lang, "bot.retry_hint", map[string]string{"id": botText(job.ID)})
	}
	if page := itemPage(job); job.State == domain.JobDone && page != "" {
		text += "\n" + b.t(lang, "bot.done", map[string]string{"url": botURL(page)}) + b.extrasResult(lang, job)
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
	const unit = 1024
	if size < unit {
		return strconv.FormatInt(size, 10) + " B"
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	value := float64(size)
	index := 0
	for value >= unit && index < len(units)-1 {
		value /= unit
		index++
	}
	return fmt.Sprintf("%.1f %s", value, units[index])
}

// durationText is "-" for streams and sites that tell no duration.
func durationText(duration time.Duration) string {
	if duration <= 0 {
		return "-"
	}
	return duration.Round(time.Second).String()
}

// collectionText shows what happens without a collection instead of nothing.
func (b *Bot) collectionText(lang string, preview *telegramPreview) string {
	switch {
	case preview.Options.Collection != "":
		return botText(preview.Options.Collection)
	case len(preview.Entries) > 1:
		return b.t(lang, "bot.collection_missing")
	default:
		return b.t(lang, "bot.collection_default")
	}
}

func validTelegramCollection(collection string) bool {
	if collection == "" || len(collection) > 200 {
		return false
	}
	for _, r := range collection {
		letter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		digit := r >= '0' && r <= '9'
		if !letter && !digit && r != '_' && r != '-' && r != '.' {
			return false
		}
	}
	return true
}

func cloneJobOptions(options domain.JobOptions) domain.JobOptions {
	cloned := options
	if options.Meta != nil {
		cloned.Meta = make(map[string][]string, len(options.Meta))
		for key, values := range options.Meta {
			cloned.Meta[key] = append([]string(nil), values...)
		}
	}
	return cloned
}

func positiveOrDefault(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}

func positiveDurationOrDefault(value, fallback time.Duration) time.Duration {
	if value > 0 {
		return value
	}
	return fallback
}

var _ ports.Notifier = (*Bot)(nil)
